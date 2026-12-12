package diff

import "testing"

func TestCompareObservedChangesAndTruncation(t *testing.T) {
	before := Snapshot{Project: "p", Windows: []Window{
		{Key: "wks:Book1", Layers: []Layer{{Key: "wks:Book1:1", Rows: 2, Cols: 3}}},
		{Key: "wks:Book2"},
		{Key: "graph:G1", Layers: []Layer{{Key: "graph:G1:1", Plots: []Item{{Key: "P1", Style: "blue"}}}}},
	}}
	after := Snapshot{Project: "p", Windows: []Window{
		{Key: "wks:Book1", Layers: []Layer{{Key: "wks:Book1:1", Rows: 3, Cols: 4}}},
		{Key: "mat:M1"},
		{Key: "graph:G1", Layers: []Layer{{Key: "graph:G1:1", Plots: []Item{{Key: "P1", Style: "black"}, {Key: "P2"}}}}},
	}}
	changes := Between(before, after)
	summary := changes.Summary()
	if summary.Added != 1 || summary.Removed != 1 || summary.Changed != 2 || summary.Coverage != "complete" {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	graph := changes.Windows[0].Layers[0]
	if len(graph.Added) != 1 || graph.Added[0] != "P2" || len(graph.Changed) != 1 || graph.Changed[0] != "P1" {
		t.Fatalf("plot change missing: %+v", graph)
	}
	after.Truncated = true
	if got := Between(before, after).Summary(); got.Removed != 0 || got.Coverage != "partial" {
		t.Fatalf("inferred removal based on incomplete data: %+v", got)
	}
	after.Project = "new"
	if got := Between(before, after).Summary(); got.Coverage != "unavailable" || got.Added != 0 || got.Changed != 0 {
		t.Fatalf("compared different projects: %+v", got)
	}
}
