package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LoopbackEndpoint validates the addresses accepted by the daemon and its proxy.
func LoopbackEndpoint(address string, allowPortZero bool) error {
	host, port, err := net.SplitHostPort(address)
	n, numberErr := strconv.Atoi(port)
	if err != nil || numberErr != nil || host != "127.0.0.1" || n < 0 || n > 65535 || n == 0 && !allowPortZero {
		return errors.New("expected 127.0.0.1:<port>")
	}
	return nil
}

type initializeReply struct {
	Result struct {
		Protocol string `json:"protocolVersion"`
		Server   struct {
			Version string `json:"version"`
			Name    string `json:"name"`
		} `json:"serverInfo"`
	} `json:"result"`
}

func (r initializeReply) matches(scene string) bool {
	return r.Result.Server.Name == "origin-mcp-"+scene && r.Result.Server.Version == Version
}

type proxy struct {
	scene     string
	client    *http.Client
	url       string
	output    io.Writer
	mu        sync.Mutex
	session   string
	protocol  string
	init      []byte
	reconnect sync.Mutex
	start     func(context.Context) error
}

func Proxy(ctx context.Context, address, scene string, input io.ReadCloser, output io.Writer, start func(context.Context) error) error {
	if !ValidScene(scene) {
		return fmt.Errorf("unknown MCP scene %q", scene)
	}
	if err := LoopbackEndpoint(address, false); err != nil {
		return err
	}
	transport := &http.Transport{DialContext: (&net.Dialer{Timeout: time.Second}).DialContext, IdleConnTimeout: 45 * time.Second}
	defer transport.CloseIdleConnections()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = input.Close() })
	defer stop()
	p := &proxy{
		scene: scene, start: start,
		client: &http.Client{Transport: transport, Timeout: 60 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		url: (&url.URL{Scheme: "http", Host: address, Path: "/mcp/" + scene}).String(), output: output,
	}
	defer p.closeSession()
	in := bufio.NewScanner(input)
	in.Buffer(make([]byte, 4096), 1<<20)
	inFlight := make(chan struct{}, 8)
	var requests sync.WaitGroup
	defer func() {
		cancel()
		requests.Wait()
	}()
	for in.Scan() {
		message := bytes.Clone(in.Bytes())
		var envelope struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(message, &envelope); err != nil {
			p.rpcError(nil, -32700, "Invalid JSON-RPC input")
			continue
		}
		switch {
		case envelope.Method == "initialize" || envelope.Method == "server/discover" || len(envelope.ID) == 0:
			p.exchange(ctx, message, envelope.ID, envelope.Method == "initialize")
		default:
			select {
			case inFlight <- struct{}{}:
				requests.Go(func() {
					defer func() { <-inFlight }()
					p.exchange(ctx, message, envelope.ID, false)
				})
			default:
				p.rpcError(envelope.ID, -32000, "Too many in-flight MCP requests")
			}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return in.Err()
}

func (p *proxy) post(ctx context.Context, message []byte, session, protocol string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(message))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	setHeaders(req, session, protocol)
	return p.client.Do(req)
}

func (p *proxy) exchange(ctx context.Context, message, id json.RawMessage, initialize bool) {
	p.mu.Lock()
	session, protocol := p.session, p.protocol
	p.mu.Unlock()
	response, err := p.post(ctx, message, session, protocol)
	// A failed dial sent no request. Never replay an ambiguous read/write failure.
	var op *net.OpError
	if p.start != nil && errors.As(err, &op) && op.Op == "dial" && ctx.Err() == nil {
		if err = p.start(ctx); err == nil {
			response, err = p.post(ctx, message, session, protocol)
		}
	}
	if err == nil && !initialize && session != "" && response.StatusCode == http.StatusNotFound {
		body, readErr := io.ReadAll(io.LimitReader(response.Body, 128))
		response.Body.Close()
		// The SDK rejects this request before dispatch. Other 404s (including
		// "session is closing") do not prove the operation was never executed.
		if readErr == nil && string(body) == "session not found\n" {
			session, protocol, err = p.restore(ctx, session)
			if err == nil {
				response, err = p.post(ctx, message, session, protocol)
			}
		}
	}
	if err != nil {
		if len(id) != 0 {
			p.rpcError(id, -32000, "Cannot reach the local Origin MCP daemon")
		}
		return
	}
	defer response.Body.Close()
	if len(id) == 0 {
		return
	}
	if response.StatusCode != http.StatusOK {
		p.rpcError(id, -32000, fmt.Sprintf("Origin MCP daemon returned HTTP %d", response.StatusCode))
		return
	}
	media, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	data, err := io.ReadAll(io.LimitReader(response.Body, (4<<20)+1))
	if err != nil || len(data) > 4<<20 || media != "application/json" || !json.Valid(data) {
		p.rpcError(id, -32000, "Invalid daemon response for the stdio proxy")
		return
	}
	if initialize {
		var outcome initializeReply
		if json.Unmarshal(data, &outcome) == nil && outcome.Result.Protocol != "" {
			if !outcome.matches(p.scene) {
				p.rpcError(id, -32000, "Unexpected daemon or version. Run origin-mcp doctor and update the shared installation.")
				return
			}
			p.mu.Lock()
			p.session, p.protocol = response.Header.Get("Mcp-Session-Id"), outcome.Result.Protocol
			p.init = message
			p.mu.Unlock()
		}
	}
	var line bytes.Buffer
	if json.Compact(&line, data) == nil {
		p.write(line.Bytes())
	}
}

// One new session per expired session, even for concurrent tool calls.
func (p *proxy) restore(ctx context.Context, expired string) (string, string, error) {
	p.reconnect.Lock()
	defer p.reconnect.Unlock()
	p.mu.Lock()
	session, protocol, init := p.session, p.protocol, p.init
	p.mu.Unlock()
	if session != expired {
		return session, protocol, nil
	}
	res, err := p.post(ctx, init, "", "")
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	var outcome initializeReply
	session = res.Header.Get("Mcp-Session-Id")
	if res.StatusCode != http.StatusOK || session == "" ||
		json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&outcome) != nil || outcome.Result.Protocol != protocol || !outcome.matches(p.scene) {
		return "", "", errors.New("daemon initialization failed")
	}
	ack, err := p.post(ctx, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), session, protocol)
	if err != nil {
		return "", "", err
	}
	defer ack.Body.Close()
	if ack.StatusCode != http.StatusAccepted {
		return "", "", errors.New("daemon initialization was not acknowledged")
	}
	p.mu.Lock()
	p.session = session
	p.mu.Unlock()
	return session, protocol, nil
}

func setHeaders(req *http.Request, session, protocol string) {
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	if protocol != "" {
		req.Header.Set("MCP-Protocol-Version", protocol)
	}
}

func (p *proxy) closeSession() {
	if p.session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, p.url, nil)
	if err != nil {
		return
	}
	setHeaders(req, p.session, p.protocol)
	if response, err := p.client.Do(req); err == nil {
		_ = response.Body.Close()
	}
}

func (p *proxy) rpcError(id json.RawMessage, code int, message string) {
	response, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": code, "message": message}})
	p.write(response)
}

func (p *proxy) write(message []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = fmt.Fprintln(p.output, strings.TrimSpace(string(message)))
}
