package compiler

import (
	"origin-mcp/pkg/state"
	"testing"
)

func TestMixedOrder(t *testing.T) {
	pol := testPolicy()
	pol.Lookup = func(s string) (state.Reference, bool) { return state.Reference{Target: state.Target{Kind: s}}, true }
	const line = `{"source":"wks","axes":{"y":{"title":"Yield (%)"}},"series":[{"kind":"line","x":{"index":0},"y":{"index":1}}]}`
	const grid = `{"source":"mat","series":[{"kind":"matrix_heatmap"}]}`
	for _, pair := range []string{line + "," + grid, grid + "," + line} {
		plan, err := CompileFigure([]byte(`{"layout":{"rows":1,"cols":2},"panels":[`+pair+`]}`), pol)
		if err != nil || !plan.Composite {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"%H", "%(1)", "%$", "a;quit"} {
		if graphText(bad) {
			t.Fatal(bad)
		}
	}
}
