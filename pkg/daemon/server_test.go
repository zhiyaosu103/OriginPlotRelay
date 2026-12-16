package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	catalogdata "origin-mcp/catalog/data"
	"origin-mcp/pkg/bridge"
	"origin-mcp/pkg/gate"
)

type fakeBridge struct {
	mu          sync.Mutex
	calls       []string
	statuses    int
	statusError error
	pingError   error
	stale       bool
}

func (f *fakeBridge) Status() (bridge.LeaseInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses++
	now := time.Now()
	if f.stale {
		now = now.Add(-40 * time.Second)
	}
	return bridge.LeaseInfo{OriginPID: 1234, Generation: "test-generation", LeaseID: "test-lease",
		UpdatedAt: now, ExpiresAt: now.Add(time.Minute)}, f.statusError
}

func (f *fakeBridge) CallInSession(_ context.Context, lease bridge.LeaseInfo, method string, params any, result any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, method)
	if lease.LeaseID != "test-lease" || lease.Generation != "test-generation" {
		return errors.New("wrong lease")
	}
	var body string
	switch method {
	case "ping":
		if f.pingError != nil {
			return f.pingError
		}
		body = `{"origin_pid":1234,"capabilities":["import_prepared_csv","l2_workflow","native_linear_fit"]}`
	case "state_snapshot":
		body = `{"project_id":"fixture","windows":[{"key":"wks:Book1"}],"truncated":false}`
	case "call_client":
		operation := params.(gate.Upstream)
		if operation.Method != gate.NativeCSVMethod {
			return errors.New("unexpected upstream method")
		}
		body = `{"value":{"__origin_mcp_type__":"WorksheetRef","data":{"book_name":"Book1","rows":3}}}`
	case "batch_exec":
		body = `{"status":"failed","completed_steps":[{"step_id":"first"}],"failed_index":1,"step_error":{"code":"fixture_error","message":"failed","next_actions":[]}}`
	case "submit_task":
		body = `{"task_id":"task-1","state":"queued"}`
	case "task_status":
		body = `{"task_id":"task-1","state":"completed","result":{"value":{"slope":2}}}`
	case "cancel_task":
		body = `{"task_id":"task-1","state":"cancelled","cancel_requested":true}`
	default:
		return errors.New("unexpected Bridge method")
	}
	return json.Unmarshal([]byte(body), result)
}

func newFixture(t *testing.T, backend *fakeBridge) (*httptest.Server, string) {
	t.Helper()
	root := t.TempDir()
	db, err := catalogdata.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	d, err := New(t.Context(), db, backend, root)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	coordinate(mux)
	for _, scene := range scenes {
		server := sync.OnceValue(func() *mcp.Server { return d.sceneServer(scene) })
		mux.Handle("/mcp/"+scene, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server() },
			&mcp.StreamableHTTPOptions{JSONResponse: true, SessionTimeout: 10 * time.Minute, MaxRequestBodyBytes: 1 << 20}))
	}
	server := httptest.NewServer(loopback(mux))
	t.Cleanup(server.Close)
	return server, root
}

func session(t *testing.T, server *httptest.Server, scene string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "m3-test", Version: "1"}, nil)
	s, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: server.URL + "/mcp/" + scene, DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func invoke(t *testing.T, s *mcp.ClientSession, tool string, args any, wantCode string) map[string]any {
	t.Helper()
	result, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	wire, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(wire, &out); err != nil {
		t.Fatal(err)
	}
	if wantCode != "" {
		e, _ := out["error"].(map[string]any)
		if !result.IsError || e["code"] != wantCode || e["recoverable"] == nil || e["next_actions"] == nil {
			t.Fatalf("%s expected %s, got %s", tool, wantCode, wire)
		}
	} else if result.IsError {
		t.Fatalf("%s: %s", tool, wire)
	}
	return out
}

func TestScenesAndResources(t *testing.T) {
	server, _ := newFixture(t, &fakeBridge{})
	for _, sc := range []struct {
		name  string
		extra []string
	}{
		{"core", nil},
		{"data", []string{"import_ref", "transform_ref", "matrix_io"}},
		{"plot", []string{"compile_figure", "plot_quick", "export_figure"}},
		{"analysis", []string{"run_analysis", "run_script", "manage_task"}},
	} {
		s := session(t, server, sc.name)
		list, err := s.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, 0, len(list.Tools))
		for _, tool := range list.Tools {
			got = append(got, tool.Name)
		}
		want := append([]string{"lookup_contract", "inspect_state", "run_batch", "inspect_visual"}, sc.extra...)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) || len(got) > 8 {
			t.Fatalf("scene %s: %v want %v", sc.name, got, want)
		}
		listed, err := s.ListResources(t.Context(), nil)
		if err != nil || len(listed.Resources) != 5 {
			t.Fatalf("scene %s resources/list: %v, %v", sc.name, listed, err)
		}
		templates, err := s.ListResourceTemplates(t.Context(), nil)
		if err != nil || len(templates.ResourceTemplates) != 4 {
			t.Fatalf("scene %s templates: %v, %v", sc.name, templates, err)
		}
		_, err = s.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "origin://contracts/analysis/run_analysis"})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s scene exposes %d tools and 4 resource templates", sc.name, len(got))
	}
	for _, tc := range []struct{ host, origin string }{{"attacker.example", ""}, {"", "https://attacker.example"}} {
		req, _ := http.NewRequest(http.MethodGet, server.URL+"/mcp/core", nil)
		req.Host = tc.host
		req.Header.Set("Origin", tc.origin)
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("invalid origin/host yielded %d", resp.StatusCode)
		}
	}
}

func TestPreflightRejectsBeforeBridge(t *testing.T) {
	backend := &fakeBridge{}
	server, root := newFixture(t, backend)
	data, plot, analysis := session(t, server, "data"), session(t, server, "plot"), session(t, server, "analysis")
	const importCSV = "origin://contracts/data/import_csv"
	const runAnalysis = "origin://contracts/analysis/run_analysis"
	const createMatrix = "origin://contracts/data/create_matrix"
	rejected := invoke(t, data, "import_ref", gate.Action{Contract: importCSV, Arguments: map[string]any{}}, "contract_invalid")
	if got := rejected["error"].(map[string]any)["contract"]; got != importCSV {
		t.Fatalf("wrong contract in response: %v", got)
	}
	invoke(t, analysis, "run_analysis", gate.Action{Contract: runAnalysis, Arguments: map[string]any{"analysis": "made_up"}}, "contract_invalid")
	invoke(t, analysis, "run_analysis", gate.Action{Contract: runAnalysis, Arguments: map[string]any{
		"analysis": "nonlinear_fit", "worksheet": "[Book1]Sheet1", "x_col": "A", "y_col": "B",
		"options": map[string]any{"function": "user_script"},
	}}, "script_risk")
	invoke(t, analysis, "run_analysis", gate.Action{Contract: runAnalysis, Arguments: map[string]any{
		"analysis": "peak_find", "worksheet": "[Book1]Sheet1", "x_col": "A", "y_col": "B", "output_sheet": "[Book]Sheet1",
	}}, "script_risk")
	invoke(t, analysis, "run_script", gate.Action{Contract: gate.ScriptContract, Arguments: map[string]any{"script": "type @V; type -b modal;"}}, "script_risk")
	outside := filepath.Join(t.TempDir(), "outside.csv")
	if err := os.WriteFile(outside, []byte("x,y\n1,2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	invoke(t, data, "import_ref", gate.Action{Contract: importCSV, Arguments: map[string]any{"path": outside}}, "path_denied")
	invoke(t, data, "import_ref", gate.Action{Contract: importCSV, Arguments: map[string]any{"path": `\\remote\share\input.csv`}}, "path_denied")
	invoke(t, data, "matrix_io", gate.Action{Contract: createMatrix, Arguments: map[string]any{"rows": 4096, "cols": 256}}, "size_limit")
	out := filepath.Join(root, "figure.png")
	invoke(t, plot, "export_figure", exportInput{outputOptions: outputOptions{Paths: []string{out}}}, "contract_invalid")
	invoke(t, plot, "export_figure", exportInput{Graph: "Graph1", outputOptions: outputOptions{Paths: []string{out}, Width: 10000}}, "contract_invalid")
	invoke(t, data, "run_batch", batchInput{Steps: []batchStep{
		{ID: "first", Action: gate.Action{Contract: createMatrix, Arguments: map[string]any{"rows": 2, "cols": 2}}},
		{ID: "second", Action: gate.Action{Contract: importCSV, Arguments: map[string]any{"path": outside}}},
	}}, "path_denied")
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.calls) != 0 || backend.statuses != 0 {
		t.Fatalf("invalid requests touched the Bridge: %+v", backend)
	}
	t.Log("contract, file, script, scale and complete-batch denials made zero Bridge calls")
}

func TestHealthCapabilityProjection(t *testing.T) {
	server, _ := newFixture(t, &fakeBridge{})
	client := session(t, server, "plot")
	for _, name := range []string{"l2_workflow", "unknown", ""} {
		result := invoke(t, client, "inspect_state", map[string]any{"scope": "health", "capability": name}, "")
		b, _ := json.Marshal(result["capabilities"])
		want := map[string]int{"l2_workflow": 1, "unknown": 0, "": 3}
		var caps []string
		if err := json.Unmarshal(b, &caps); err != nil || len(caps) != want[name] || len(caps) == 1 && caps[0] != name {
			t.Fatal(name, result)
		}
	}
	invoke(t, client, "inspect_state", map[string]any{"scope": "project", "capability": "x"}, "contract_invalid")
}

func TestBridgeReadinessAndSessionHandles(t *testing.T) {
	backend := &fakeBridge{}
	server, root := newFixture(t, backend)
	owner, stranger := session(t, server, "data"), session(t, server, "data")
	path := filepath.Join(root, "sample.csv")
	if err := os.WriteFile(path, []byte("x,y\n1,2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	action := gate.Action{Contract: "origin://contracts/data/import_csv", Arguments: map[string]any{"path": path}}
	backend.mu.Lock()
	backend.statusError = os.ErrNotExist
	backend.mu.Unlock()
	invoke(t, owner, "import_ref", action, "bridge_unavailable")
	backend.mu.Lock()
	if len(backend.calls) != 0 {
		backend.mu.Unlock()
		t.Fatal("missing lease caused a Bridge call")
	}
	backend.statusError, backend.stale = nil, true
	backend.mu.Unlock()
	invoke(t, owner, "import_ref", action, "lease_expired")
	backend.mu.Lock()
	if len(backend.calls) != 0 {
		backend.mu.Unlock()
		t.Fatal("stale lease caused a Bridge call")
	}
	backend.stale, backend.pingError = false, context.DeadlineExceeded
	backend.mu.Unlock()
	invoke(t, owner, "import_ref", action, "bridge_unavailable")
	backend.mu.Lock()
	if !slices.Equal(backend.calls, []string{"ping"}) {
		backend.mu.Unlock()
		t.Fatal("operation reached an unresponsive Bridge")
	}
	backend.pingError = nil
	backend.mu.Unlock()
	imported := invoke(t, owner, "import_ref", action, "")
	if _, err := owner.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: imported["uri"].(string)}); err != nil {
		t.Fatal(err)
	}
	snapshot := invoke(t, owner, "inspect_state", inspectInput{Scope: "project"}, "")
	req := &mcp.ReadResourceParams{URI: snapshot["uri"].(string)}
	if _, err := stranger.ReadResource(t.Context(), req); err == nil {
		t.Fatal("state leaked to another session")
	}
	if _, err := owner.ReadResource(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	batch := invoke(t, owner, "run_batch", batchInput{Steps: []batchStep{
		{ID: "first", Action: action}, {ID: "second", Action: action},
	}}, "")
	if batch["status"] != "failed" || batch["failed_index"] != float64(1) || batch["completed_count"] != float64(1) {
		t.Fatalf("incomplete batch feedback: %v", batch)
	}
	t.Log("missing/stale leases made zero calls; unresponsive Bridge received only ping; session resources are isolated")
}

func TestTaskHandles(t *testing.T) {
	server, _ := newFixture(t, &fakeBridge{})
	owner, stranger := session(t, server, "analysis"), session(t, server, "analysis")
	receipt := invoke(t, owner, "manage_task", taskInput{Operation: "submit", Action: &gate.Action{
		Contract:  "origin://contracts/analysis/run_analysis",
		Arguments: map[string]any{"analysis": "linear_fit", "worksheet": "[Book1]Sheet1", "x_col": "A", "y_col": "B"},
	}}, "")
	handle := receipt["handle"].(string)
	invoke(t, stranger, "manage_task", taskInput{Operation: "status", Handle: handle}, "task_not_found")
	status := invoke(t, owner, "manage_task", taskInput{Operation: "status", Handle: handle}, "")
	if status["state"] != "completed" || status["uri"] == nil {
		t.Fatalf("invalid status result: %v", status)
	}
	status = invoke(t, owner, "manage_task", taskInput{Operation: "cancel", Handle: handle}, "")
	if status["state"] != "cancelled" {
		t.Fatalf("invalid cancel: %v", status)
	}
}

func TestExportRequiresGuardedBridge(t *testing.T) {
	backend := &fakeBridge{}
	server, root := newFixture(t, backend)
	plot := session(t, server, "plot")
	invoke(t, plot, "export_figure", exportInput{Graph: "Graph1", outputOptions: outputOptions{Paths: []string{filepath.Join(root, "plot.png")}}}, "bridge_update_required")
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if !slices.Equal(backend.calls, []string{"ping"}) {
		t.Fatal("export was dispatched to a Bridge without a PNG guard")
	}
}

func TestStdioProxySDK(t *testing.T) {
	t.Run("form", func(t *testing.T) { testStdioWorkspace(t, false) })
	t.Run("configured", func(t *testing.T) { testStdioWorkspace(t, true) })
}

func testStdioWorkspace(t *testing.T, configured bool) {
	root := t.TempDir()
	grant := ""
	if configured {
		grant = root
	}
	httpServer, _ := newFixture(t, &fakeBridge{})
	db, err := catalogdata.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d, err := New(t.Context(), db, &fakeBridge{}, grant)
	if err != nil {
		t.Fatal(err)
	}
	proxyInput, clientOutput := io.Pipe()
	clientInput, proxyOutput := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- d.Stdio(ctx, strings.TrimPrefix(httpServer.URL, "http://"), "plot", proxyInput, proxyOutput)
		_ = proxyOutput.Close()
	}()
	root = filepath.Join(root, "session files")
	var count atomic.Int32
	sdk := mcp.NewClient(&mcp.Implementation{Name: "proxy-test", Version: "1"}, &mcp.ClientOptions{
		ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			if req.Params.Mode != "form" {
				return nil, errors.New("expected form")
			}
			if count.Add(1) == 1 {
				return &mcp.ElicitResult{Action: "decline"}, nil
			}
			return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"directory": root}}, nil
		},
	})
	s, err := sdk.Connect(ctx, &mcp.IOTransport{Reader: clientInput, Writer: clientOutput}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	result, err := s.ListTools(ctx, nil)
	if err != nil || len(result.Tools) != 7 {
		t.Fatalf("proxy tools/list: %v, %v", result, err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "test.csv")
	if err := os.WriteFile(file, []byte("x,y\n1,2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	in := inspectInput{Scope: "file", Path: file}
	var expected int32
	if !configured {
		invoke(t, s, "inspect_state", in, "path_denied")
		expected = 2
	}
	invoke(t, s, "inspect_state", in, "")
	invoke(t, s, "inspect_state", in, "")
	invoke(t, s, "inspect_state", inspectInput{Scope: "file", Path: filepath.Join(t.TempDir(), "outside.csv")}, "path_denied")
	if count.Load() != expected {
		t.Fatal(count.Load())
	}
	out := invoke(t, s, "inspect_state", inspectInput{Scope: "project"}, "")
	if _, err := s.ReadResource(ctx, &mcp.ReadResourceParams{URI: out["uri"].(string)}); err != nil {
		t.Fatalf("proxy did not preserve the daemon session: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("proxy did not close after stdio EOF")
	}
}

func TestM4DryRunAndRejectedPlansNeverReachBridge(t *testing.T) {
	backend := &fakeBridge{}
	server, _ := newFixture(t, backend)
	client := session(t, server, "plot")
	for _, request := range []struct {
		body string
		code string
	}{
		{`{"workflow":{"steps":[{"id":"matrix","op":"matrix","args":{"rows":2,"cols":2}}]},"dry_run":true}`, ""},
		{`{"workflow":{"steps":[{"id":"matrix","op":"matrix","args":{"rows":2,"cols":2}},{"id":"use","op":"import","args":{"source":"$matrix.ref"}}]}}`, "contract_invalid"},
		{`{"workflow":{"steps":[{"id":"file","op":"file","args":{"path":"outside.csv"}}]}}`, "path_denied"},
	} {
		out := invoke(t, client, "run_batch", json.RawMessage(request.body), request.code)
		if request.code == "" && out["status"] != "planned" {
			t.Fatalf("dry-run returned %v", out)
		}
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.statuses != 0 || len(backend.calls) != 0 {
		t.Fatalf("dry-run or invalid plan reached the Bridge: %+v", backend)
	}
}
