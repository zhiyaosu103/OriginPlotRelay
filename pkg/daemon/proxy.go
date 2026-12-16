package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"origin-mcp/pkg/gate"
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

// One stdio transport owns one workspace grant for its lifetime.
func (d *Daemon) Stdio(ctx context.Context, address, scene string, input io.ReadCloser, output io.Writer) error {
	if !ValidScene(scene) {
		return fmt.Errorf("unknown scene %q", scene)
	}
	if err := LoopbackEndpoint(address, false); err != nil {
		return err
	}
	d.address = address
	server := d.sceneServer(scene)
	var mu sync.Mutex
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != "tools/call" && method != "resources/read" {
				return next(ctx, method, req)
			}
			mu.Lock()
			defer mu.Unlock()
			if call, ok := req.(*mcp.CallToolRequest); ok && d.gate.RootCount() == 0 {
				if path := firstPath(call.Params.Arguments); path != "" {
					if result := d.authorize(ctx, call, filepath.Dir(path)); result != nil {
						return result, nil
					}
				}
			}
			return next(ctx, method, req)
		}
	})
	return server.Run(ctx, &mcp.IOTransport{Reader: input, Writer: writer{output}})
}

type writer struct{ io.Writer }

func (writer) Close() error { return nil }

// The first absolute path is only a form suggestion. Only the user's
// submitted directory is installed, and Gate.File checks every actual path.
func firstPath(raw json.RawMessage) string {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	for {
		token, err := dec.Token()
		if err != nil {
			return ""
		}
		if s, ok := token.(string); ok && filepath.IsAbs(s) {
			return s
		}
	}
}

func (d *Daemon) authorize(ctx context.Context, call *mcp.CallToolRequest, suggestion string) *mcp.CallToolResult {
	denied := func(message string) *mcp.CallToolResult {
		result, _, _ := toolError(gate.Reject("path_denied", message, "", true, "confirm a directory in the MCP form or configure stdio --workspace-root <directory> and reconnect"))
		return result
	}
	caps := call.ClientCapabilities()
	if caps == nil || caps.Elicitation == nil || (caps.Elicitation.Form == nil && caps.Elicitation.URL != nil) {
		return denied("This client does not support MCP form elicitation. File access is disabled.")
	}
	field := map[string]any{"type": "string", "title": "Workspace directory (absolute path)", "minLength": 1}
	if filepath.Dir(suggestion) != suggestion && !strings.HasPrefix(suggestion, "\\\\") && !strings.HasPrefix(suggestion, "//") {
		field["default"] = suggestion
	}
	prompt := &mcp.ElicitParams{Mode: "form", Message: "Allow OriginPlotRelay to read and write files under this directory for this MCP session? Edit the path or decline.",
		RequestedSchema: map[string]any{"type": "object", "properties": map[string]any{"directory": field}, "required": []string{"directory"}}}
	var answer *mcp.ElicitResult
	if call.ProtocolVersion() >= "2026-07-28" {
		if len(call.Params.InputResponses) == 0 {
			return &mcp.CallToolResult{InputRequests: mcp.InputRequestMap{"workspace": prompt}}
		}
		answer, _ = call.Params.InputResponses["workspace"].(*mcp.ElicitResult)
	} else {
		var err error
		answer, err = call.Session.Elicit(ctx, prompt)
		if err != nil {
			return denied("Workspace confirmation failed.")
		}
	}
	if answer == nil || answer.Action != "accept" {
		return denied("Workspace access was not granted.")
	}
	path, _ := answer.Content["directory"].(string)
	scoped, err := d.gate.WithRoots([]string{path})
	if err != nil {
		return denied("Choose an existing local directory below a drive root.")
	}
	d.gate = scoped
	return nil
}

// Keep the response body open for the duration of an Origin operation.
// Disconnecting (including client process exit) releases the shared slot.
func coordinate(mux *http.ServeMux) {
	slot := make(chan struct{}, 1)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(Health{"OriginPlotRelay", Version})
	})
	mux.HandleFunc("POST /reserve", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Origin-Relay") != Version {
			http.Error(w, "version mismatch", 409)
			return
		}
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		case <-r.Context().Done():
			return
		}
		w.Header().Set("X-Origin-Relay", Version)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
}
func reserve(ctx context.Context, address string) (func(), error) {
	req, err := http.NewRequestWithContext(ctx, "POST", "http://"+address+"/reserve", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Origin-Relay", Version)
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: (&net.Dialer{Timeout: time.Second}).DialContext, ResponseHeaderTimeout: 120 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, gate.Reject("origin_unavailable", "Origin coordinator unavailable.", "", true, "open Origin and retry")
	}
	if resp.StatusCode != 200 || resp.Header.Get("X-Origin-Relay") != Version {
		resp.Body.Close()
		return nil, errors.New("unexpected Origin coordinator version")
	}
	return func() { resp.Body.Close() }, nil
}
