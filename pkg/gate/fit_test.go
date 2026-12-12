package gate

import "testing"

func TestPeakGroupValidation(t *testing.T) {
	g := new(Gate)
	for i, group := range []any{
		[]any{284., 1., 1.45, .5},
		[]any{284., 0., 1.45, .5},
		[]any{284., 1., 1.45, -.5},
		[]any{284., 1., 1.45},
		[]any{284., 1., ";exit", .5},
		[]any{284., 1., 1e7, .5},
	} {
		options := map[string]any{"function": "ShirleyVoigt", "eta": .35, "groups": []any{group}}
		args := map[string]any{"analysis": "nonlinear_fit", "worksheet": "[Book1]Sheet1", "x_col": "A", "y_col": "B", "options": options}
		if err := g.checkRoute("run_analysis", args); (err == nil) != (i == 0) {
			t.Fatalf("group %d: %v", i, err)
		}
		options["ignored"] = true
		if g.checkRoute("run_analysis", args) == nil {
			t.Fatal("unknown argument accepted")
		}
	}
}
