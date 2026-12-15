package daemon

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestQuickPreflight(t *testing.T) {
	b := &fakeBridge{}
	server, root := newFixture(t, b)
	plot := session(t, server, "plot")
	in := filepath.Join(root, "data.csv")
	if err := os.WriteFile(in, []byte("x,y\n1,2\n2,4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	paths := []string{filepath.Join(root, "a.png"), filepath.Join(root, "a.svg"), filepath.Join(root, "a.opju")}
	q := map[string]any{"csv": in, "paths": paths, "dpi": 300}
	req := map[string]any{"quick": q, "dry_run": true}
	out := invoke(t, plot, "run_batch", req, "")
	if out["status"] != "planned" || len(out["steps"].([]any)) != 6 {
		t.Fatal(out)
	}
	req["workflow"] = map[string]any{}
	invoke(t, plot, "run_batch", req, "contract_invalid")
	delete(req, "workflow")
	req["dry_run"] = false
	paths[2] = filepath.Join(t.TempDir(), "out.opju")
	invoke(t, plot, "run_batch", req, "path_denied")
	paths[2] = in + ".opju"
	if err := os.WriteFile(paths[2], []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	invoke(t, plot, "run_batch", req, "overwrite_required")
	invoke(t, plot, "export_figure", map[string]any{"paths": []string{paths[1]}, "graph_name": "bad;name"}, "contract_invalid")
	invoke(t, plot, "export_figure", map[string]any{"paths": []string{paths[1]}, "graph_name": "Graph1", "dpi": 300}, "contract_invalid")
	invoke(t, plot, "export_figure", map[string]any{"paths": []string{paths[2]}, "overwrite": true}, "bridge_update_required")
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.calls) != 1 || b.calls[0] != "ping" {
		t.Fatal(b.calls)
	}
	if _, err := os.Stat(paths[0]); !os.IsNotExist(err) {
		t.Fatal("partial export")
	}
}

func TestDaemonDiagnostics(t *testing.T) {
	server, _ := newFixture(t, &fakeBridge{})
	resp, err := http.Get(server.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var h Health
	if json.NewDecoder(resp.Body).Decode(&h) != nil || h.Service != "OriginPlotRelay" || h.Version != Version || h.Roots != 1 {
		t.Fatal(h)
	}
}
