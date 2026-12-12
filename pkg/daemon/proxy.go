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

type proxy struct {
	client   *http.Client
	url      string
	output   io.Writer
	mu       sync.Mutex
	session  string
	protocol string
}

func Proxy(ctx context.Context, address, scene string, input io.ReadCloser, output io.Writer) error {
	if !ValidScene(scene) {
		return fmt.Errorf("unknown MCP scene %q", scene)
	}
	if err := LoopbackEndpoint(address, false); err != nil {
		return err
	}
	transport := &http.Transport{DialContext: (&net.Dialer{Timeout: time.Second}).DialContext}
	defer transport.CloseIdleConnections()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = input.Close() })
	defer stop()
	p := &proxy{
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

func (p *proxy) exchange(ctx context.Context, message, id json.RawMessage, initialize bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(message))
	if err != nil {
		p.rpcError(id, -32000, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	p.setHeaders(req)
	response, err := p.client.Do(req)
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
		var outcome struct {
			Result struct {
				Protocol string `json:"protocolVersion"`
			} `json:"result"`
		}
		if json.Unmarshal(data, &outcome) == nil && outcome.Result.Protocol != "" {
			p.mu.Lock()
			p.session, p.protocol = response.Header.Get("Mcp-Session-Id"), outcome.Result.Protocol
			p.mu.Unlock()
		}
	}
	var line bytes.Buffer
	if json.Compact(&line, data) == nil {
		p.write(line.Bytes())
	}
}

func (p *proxy) setHeaders(req *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session != "" {
		req.Header.Set("Mcp-Session-Id", p.session)
	}
	if p.protocol != "" {
		req.Header.Set("MCP-Protocol-Version", p.protocol)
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
	p.setHeaders(req)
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
