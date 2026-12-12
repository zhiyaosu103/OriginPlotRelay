package compiler

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"origin-mcp/pkg/state"
)

func testPolicy() Policy {
	return Policy{
		CSV:    func(path string) (string, error) { return path, nil },
		Output: func(path string, _ bool) (string, error) { return path, nil },
		Lookup: func(name string) (state.Reference, bool) {
			return state.Reference{Target: state.Target{Kind: "wks", Book: "Book1", Sheet: 1}}, name == "ref:wks:test"
		},
	}
}

func TestWorkflowCompile(t *testing.T) {
	raw := json.RawMessage(`{"steps":[
		{"id":"csv","op":"file","args":{"path":"input.csv"}},
		{"id":"sheet","op":"import","args":{"source":"$csv.ref"}},
		{"id":"plot","op":"figure","args":{"style":"publication","panels":[{"source":"$sheet.ref","series":[{"kind":"errorbar","x":{"index":0},"y":{"index":1},"y_error":{"index":2}}]}]}},
		{"id":"export","op":"export","args":{"path":"plot.png","source":"$plot.ref","width":1600,"dpi":300,"overwrite":false}}
	]}`)
	first, err := Compile(raw, testPolicy())
	if err != nil {
		t.Fatal(err)
	}
	second, err := Compile(raw, testPolicy())
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("nondeterministic plan: %v, %v", second, err)
	}
	if got := first.Instructions[1].Params["source"]; got != "$csv.ref" || len(first.Steps) != 4 || first.Steps[3].Produces != "artifact" {
		t.Fatalf("workflow not compiled to references: %+v", first)
	}
}

func TestRejectInvalidPlansAndPreservePathFailure(t *testing.T) {
	for _, raw := range []string{
		"    ",
		`{"steps":[{"id":"x","op":"import","args":{"source":"$future.ref"}}]}`,
		`{"steps":[{"id":"x","op":"matrix","args":{"rows":2,"cols":2}},{"id":"y","op":"import","args":{"source":"$x.ref"}}]}`,
		`{"steps":[{"id":"x","op":"matrix","args":{"rows":512,"cols":2}}]}`,
		`{"steps":[{"id":"x","op":"derive","args":{"source":"ref:wks:test","column":{"index":1},"label":"v","scale":1,"formula":"1+1"}}]}`,
		`{"steps":[{"id":"x","op":"figure","args":{"panels":[{"kind":"errorbar","source":"ref:wks:test","x":{"index":0},"y":{"index":1}}]}}]}`,
	} {
		if _, err := Compile(json.RawMessage(raw), testPolicy()); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	policy := testPolicy()
	pathErr := errors.New("path check failed")
	policy.CSV = func(string) (string, error) { return "", pathErr }
	_, err := Compile(json.RawMessage(`{"steps":[{"id":"x","op":"file","args":{"path":"missing.csv"}}]}`), policy)
	var invalid *ValidationError
	if !errors.Is(err, pathErr) || !errors.As(err, &invalid) || invalid.Index != 0 {
		t.Fatalf("expected the path error for step 0, got %v", err)
	}
}

func TestBuiltInSchemaExamples(t *testing.T) {
	for _, resource := range Resources() {
		data, err := json.Marshal(resource.Body["input_schema"])
		if err != nil {
			t.Fatal(err)
		}
		var schema jsonschema.Schema
		if err := json.Unmarshal(data, &schema); err != nil {
			t.Fatal(err)
		}
		resolved, err := schema.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := resolved.Validate(resource.Body["example"]); err != nil {
			t.Fatalf("%s: %v", resource.URI, err)
		}
	}
}

func TestScientificSeriesGuards(t *testing.T) {
	for _, series := range []string{
		`{"kind":"line","x":{"index":0},"y":{"index":1},"axis":"y2"}`,
		`{"kind":"scatter","x":{"index":0},"y":{"index":1},"color":"red;exit"}`,
		`{"kind":"line","x":{"index":0},"y":{"index":1},"opacity":2}`,
		`{"kind":"errorbar","x":{"index":0},"y":{"index":1}}`,
		`{"kind":"ternary","x":{"index":0},"y":{"index":1},"z":{"index":1}}`,
		`{"kind":"matrix_heatmap"}`,
	} {
		raw := `{"panels":[{"source":"ref:wks:test","series":[` + series + `]}]}`
		if _, err := CompileFigure([]byte(raw), testPolicy()); err == nil {
			t.Errorf("accepted %s", series)
		}
	}
}

func TestIndependentTrackBindings(t *testing.T) {
	panel := map[string]any{"source": "ref:wks:test", "series": []any{map[string]any{"kind": "hexbin", "x": map[string]int{"index": 0}, "y": map[string]int{"index": 1}}}, "axes": map[string]any{"x": Axis{Limits: []float64{0, 1}}, "y": Axis{Limits: []float64{0, 1}}}}
	track := Track{Source: "ref:wks:test", Kind: "line", Columns: []int{0, 1}, Color: "#001122", Position: "right"}
	for i, ts := range [][]Track{{track}, {track, track}, {{Source: track.Source, Kind: "line", Columns: []int{1, 1}, Color: track.Color, Position: "top"}}, {{Source: "other", Kind: "line", Columns: track.Columns, Color: track.Color, Position: "top"}}, {{Source: track.Source, Kind: "line", Columns: track.Columns, Color: ";exit", Position: "top"}}} {
		panel["tracks"] = ts
		b, _ := json.Marshal(map[string]any{"panels": []any{panel}})
		plan, err := CompileFigure(b, testPolicy())
		if i == 0 {
			if err != nil || !plan.Tracks || len(plan.References) != 2 {
				t.Fatal(err, plan)
			}
		} else if err == nil {
			t.Fatalf("invalid track %d was accepted", i)
		}
	}
}
