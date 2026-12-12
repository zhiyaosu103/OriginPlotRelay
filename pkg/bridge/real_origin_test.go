package bridge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRealOriginBridge(t *testing.T) {
	if os.Getenv("ORIGIN_MCP_RUN_REAL_TEST") != "1" {
		t.Skip("run against an isolated Origin instance")
	}
	client, err := New("", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var runtime struct {
		OriginVersion string `json:"origin_version"`
		PythonVersion string `json:"python_version"`
		OriginPro     string `json:"originpro_version"`
	}
	if err := client.Call(ctx, "ping", nil, &runtime); err != nil {
		t.Fatal(err)
	}
	if runtime.OriginVersion == "" || runtime.PythonVersion == "" || runtime.OriginPro == "" {
		t.Fatalf("incomplete runtime: %+v", runtime)
	}
	t.Logf("Origin %s, Python %s, originpro %s", runtime.OriginVersion, runtime.PythonVersion, runtime.OriginPro)

	cols := []map[string]any{{"label": "x", "axis": "X", "values": []int{1, 2, 3}},
		{"label": "y", "axis": "Y", "values": []int{2, 4, 6}}}
	input := map[string]any{"name": "M1 synthetic batch", "columns": cols}
	batch := map[string]any{"steps": []map[string]any{
		{"step_id": "data", "method": "create_worksheet", "params": input},
		{"step_id": "state", "method": "state_snapshot", "params": map[string]any{
			"scope": "windows", "window_keys": []string{"$data.window_key"},
		}},
		{"step_id": "invalid", "method": "create_worksheet", "params": map[string]any{}},
	}}
	var report struct {
		Status      string `json:"status"`
		FailedIndex int    `json:"failed_index"`
		Completed   []struct {
			Result json.RawMessage `json:"result"`
		} `json:"completed_steps"`
	}
	if err := client.Call(ctx, "batch_exec", batch, &report); err != nil {
		t.Fatal(err)
	}
	if report.Status != "failed" || report.FailedIndex != 2 || len(report.Completed) != 2 {
		t.Fatalf("unexpected batch report: %+v", report)
	}
	var snapshot struct {
		Truncated bool `json:"truncated"`
		Windows   []struct {
			Layers []struct{ Rows, Cols int } `json:"layers"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(report.Completed[1].Result, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.Truncated || len(snapshot.Windows) != 1 || len(snapshot.Windows[0].Layers) != 1 ||
		snapshot.Windows[0].Layers[0].Rows != 3 || snapshot.Windows[0].Layers[0].Cols != 2 {
		t.Fatalf("unexpected Origin snapshot: %s", report.Completed[1].Result)
	}
	t.Logf("batch stopped at step 2; read back the new 3×2 worksheet")

	l, err := client.readLease()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"name": "M1 replay worksheet", "columns": cols})
	if err != nil {
		t.Fatal(err)
	}
	req := request{
		Version: protocolVersion, ID: "m1-worksheet-replay", Method: "create_worksheet", Params: data,
		Token: l.Token, Generation: l.Generation, LeaseID: l.LeaseID,
	}
	first, _, err := exchange(ctx, l, req)
	if err != nil || first.Error != nil {
		t.Fatalf("first request: %+v %v", first, err)
	}
	second, _, err := exchange(ctx, l, req)
	if err != nil || second.Error != nil || string(first.Result) != string(second.Result) {
		t.Fatalf("replayed request: %+v %v", second, err)
	}
	var project struct {
		Windows []struct {
			Name   string `json:"long_name"`
			Kind   string `json:"kind"`
			Layers []struct {
				Rows    int               `json:"rows"`
				Cols    int               `json:"cols"`
				Plots   []json.RawMessage `json:"plots"`
				Objects []json.RawMessage `json:"objects"`
			} `json:"layers"`
		} `json:"windows"`
	}
	if err := client.Call(ctx, "state_snapshot", map[string]string{"scope": "project"}, &project); err != nil {
		t.Fatal(err)
	}
	count := 0
	var matrixOK, graphOK bool
	for _, item := range project.Windows {
		if item.Name == "M1 replay worksheet" {
			count++
		}
		if item.Name == "M1 matrix fixture" {
			matrixOK = item.Kind == "mat" && len(item.Layers) == 1 && item.Layers[0].Rows == 2 &&
				item.Layers[0].Cols == 3 && len(item.Layers[0].Objects) == 1
		}
		if item.Name == "M1 graph fixture" {
			graphOK = item.Kind == "graph" && len(item.Layers) == 1 && len(item.Layers[0].Plots) == 1
		}
	}
	if count != 1 {
		t.Fatalf("duplicate request created %d worksheets", count)
	}
	if !matrixOK || !graphOK {
		t.Fatalf("snapshot omitted matrix or graph details: %+v", project)
	}
	t.Log("same request ID created one worksheet; matrix and graph fingerprints read back")

	task, err := client.SubmitTask(ctx, "state_snapshot", map[string]string{"scope": "project"})
	if err != nil || task.State != "queued" {
		t.Fatalf("submit snapshot: %+v %v", task, err)
	}
	pollCtx, cancelPoll := context.WithTimeout(ctx, 3*time.Second)
	defer cancelPoll()
	task, err = client.WaitTask(pollCtx, task.ID, 20*time.Millisecond)
	if err != nil || task.State != "completed" || len(task.Result) == 0 {
		t.Fatalf("poll snapshot: %+v %v", task, err)
	}
	t.Log("cooperative task completed with sustained status polling")

	{
		path := filepath.Join(filepath.Dir(client.path), "origin-mcp-csv-1.ready.csv")
		if err := os.WriteFile(path, []byte("X,Y\n1,2\n2,4\n3,6\n"), 0600); err != nil {
			t.Fatal(err)
		}
		var imported struct {
			Value struct {
				Type string `json:"__origin_mcp_type__"`
				Data struct {
					Rows    int      `json:"rows"`
					Columns []string `json:"columns"`
				} `json:"data"`
			} `json:"value"`
		}
		err := client.Call(ctx, "call_client", map[string]any{
			"method": "import_prepared_csv", "kwargs": map[string]any{
				"path": path, "book_name": "M1 Native CSV", "rows": 3, "cols": 2, "last_nonempty_row": 3,
			},
		}, &imported)
		if err != nil || imported.Value.Type != "WorksheetRef" || imported.Value.Data.Rows != 3 ||
			len(imported.Value.Data.Columns) != 2 {
			t.Fatalf("native CSV import: %+v %v", imported, err)
		}
		t.Log("native CSV import returned a 3-row WorksheetRef")
	}
}
