package compiler

import (
	"encoding/json"
	"testing"
)

func TestPublicationFigure(t *testing.T) {
	const line = `{"source":"ref:wks:test","series":[{"kind":"line","name":"Mean","x":{"index":0},"y":{"index":1}}],"axes":{"x":{"limits":[0,5]},"y":{"limits":[0,5]}}`
	const tri = `{"source":"ref:wks:test","series":[{"kind":"ternary_contour","x":{"index":0},"y":{"index":1},"z":{"index":2}`
	for _, tc := range []struct {
		ok   bool
		body string
	}{
		{true, line + `,"equal_aspect":true,"legend":true,"legend_position":"se"},` + line + `,"inset":{"parent":0,"box":[0.5,0.1,0.4,0.4]}}`},
		{false, line + `,"legend_position":"west"}`},
		{false, line + `},` + line + `,"inset":{"parent":0,"box":[0.8,0.5,0.4,0.4]}}`},
		{false, line + `,"colormap":"viridis"}`},
		{false, tri + `}]}`},
		{false, tri + `,"response":{"index":2}}]}`},
		{true, tri + `,"response":{"index":3}}],"colormap":"viridis","levels":[1,2,4]}`},
		{false, tri + `,"response":{"index":3}}],"levels":[1,2,1]}`},
	} {
		_, err := CompileFigure(json.RawMessage(`{"panels":[`+tc.body+`]}`), testPolicy())
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.body, err)
		}
	}
}
func TestBoundedMaskedMatrix(t *testing.T) {
	for _, tc := range []struct {
		ok   bool
		args string
	}{
		{false, `{"data":[[1,null]]}`}, {true, `{"allow_missing":true,"data":[[1,null]],"xymap":[0,1,2,3]}`},
		{false, `{"rows":201,"cols":200}`}, {true, `{"rows":200,"cols":200}`},
		{false, `{"data":[[1]],"xymap":[1,0,0,1]}`},
	} {
		_, err := Compile(json.RawMessage(`{"steps":[{"id":"m","op":"matrix","args":`+tc.args+`}]}`), testPolicy())
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.args, err)
		}
	}
}
