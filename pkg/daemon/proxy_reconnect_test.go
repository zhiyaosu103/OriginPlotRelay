package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestProxyRestoresExpiredSession(t *testing.T) {
	server, _ := newFixture(t, &fakeBridge{})
	var output bytes.Buffer
	p := &proxy{scene: "plot", client: server.Client(), url: server.URL + "/mcp/plot", output: &output}
	ctx := t.Context()
	p.exchange(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`), json.RawMessage("1"), true)
	p.exchange(ctx, []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), nil, false)
	if p.session == "" {
		t.Fatal(output.String())
	}
	expired := p.session
	p.closeSession()
	output.Reset()
	var wg sync.WaitGroup
	for i := 2; i <= 5; i++ {
		wg.Go(func() {
			p.exchange(ctx, []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/list"}`, i)), json.RawMessage(fmt.Sprint(i)), false)
		})
	}
	wg.Wait()
	defer p.closeSession()
	if expired == p.session {
		t.Fatal("session was not renewed")
	}
	seen := make(map[int]bool)
	for _, line := range bytes.Split(bytes.TrimSpace(output.Bytes()), []byte("\n")) {
		var reply struct {
			ID     int
			Result struct{ Tools []json.RawMessage }
		}
		if json.Unmarshal(line, &reply) != nil || len(reply.Result.Tools) == 0 || reply.ID < 2 || reply.ID > 5 || seen[reply.ID] {
			t.Fatalf("invalid or duplicate response: %.200s", line)
		}
		seen[reply.ID] = true
	}
	if len(seen) != 4 {
		t.Fatal("missing responses")
	}
}

func TestProxyDoesNotReplayAmbiguousFailures(t *testing.T) {
	for _, body := range []string{"session is closing", "unknown endpoint", "disconnect"} {
		t.Run(body, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if body == "disconnect" {
					panic(http.ErrAbortHandler)
				}
				http.Error(w, body, http.StatusNotFound)
			}))
			defer server.Close()
			var output bytes.Buffer
			p := &proxy{scene: "plot", client: server.Client(), url: server.URL, output: &output, session: "known",
				start: func(context.Context) error { t.Error("unexpected start"); return nil }}
			p.exchange(t.Context(), []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`), json.RawMessage("1"), false)
			if calls.Load() != 1 || !strings.Contains(output.String(), `"error"`) {
				t.Fatalf("calls=%d, response=%s", calls.Load(), output.String())
			}
		})
	}
}
