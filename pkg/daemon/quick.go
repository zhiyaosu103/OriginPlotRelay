package daemon

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"origin-mcp/pkg/gate"
)

type outputOptions struct {
	Paths     []string `json:"paths,omitempty" jsonschema:"Absolute outputs (.png .svg .opju). OPJU copies the whole project."`
	Width     int      `json:"width,omitempty" jsonschema:"PNG width in pixels. Default 1600. Max 2400."`
	DPI       int      `json:"dpi,omitempty" jsonschema:"PNG only. 72 to 1200."`
	Overwrite bool     `json:"overwrite,omitempty" jsonschema:"Default false for every path."`
}

type exportInput struct {
	Graph string `json:"graph_name,omitempty" jsonschema:"Graph short name required for PNG or SVG."`
	outputOptions
}

type quickInput struct {
	CSV    string `json:"csv" jsonschema:"Absolute CSV path."`
	X      int    `json:"x,omitempty" jsonschema:"Zero-based X index. Default 0."`
	Y      *int   `json:"y,omitempty" jsonschema:"Zero-based Y index. Default 1."`
	Kind   string `json:"kind,omitempty" jsonschema:"line (default) scatter line_symbol or column."`
	XTitle string `json:"x_title,omitempty"`
	YTitle string `json:"y_title,omitempty"`
	outputOptions
}

func (o outputOptions) workflow(steps []any, graph string) (map[string]any, error) {
	if len(o.Paths) > 3 || len(steps) == 0 && len(o.Paths) == 0 {
		return nil, gate.Reject("contract_invalid", "Supply at most one path per format. Export needs at least one path.", "", false, "correct the request fields")
	}
	seen := map[string]bool{}
	for _, path := range o.Paths {
		format := strings.ToLower(filepath.Ext(path))
		if seen[format] || (format != ".png" && format != ".svg" && format != ".opju") {
			return nil, gate.Reject("contract_invalid", "Use distinct PNG, SVG or OPJU extensions.", "", false, "correct the request fields")
		}
		seen[format] = true
		a := map[string]any{"path": path, "overwrite": o.Overwrite}
		if format != ".opju" {
			if graph == "" {
				a["source"] = "$figure.ref"
			} else {
				a["graph_name"] = graph
			}
		}
		if format == ".png" {
			if o.Width == 0 {
				o.Width = 1600
			}
			a["width"], a["dpi"] = o.Width, o.DPI
		}
		steps = append(steps, map[string]any{"id": format[1:], "op": "export", "args": a})
	}
	if !seen[".png"] && (o.Width != 0 || o.DPI != 0) {
		return nil, gate.Reject("contract_invalid", "Only PNG uses width or dpi.", "", false, "correct the request fields")
	}
	return map[string]any{"steps": steps}, nil
}

func (d *Daemon) exportFigure(ctx context.Context, owner *mcp.ServerSession, in exportInput) (map[string]any, error) {
	for _, path := range in.Paths {
		if !strings.EqualFold(filepath.Ext(path), ".opju") && in.Graph == "" {
			return nil, gate.Reject("contract_invalid", "PNG and SVG require graph_name.", "", false, "get the short name from inspect_state project")
		}
	}
	workflow, err := in.workflow(nil, in.Graph)
	if err != nil {
		return nil, err
	}
	return d.runWorkflow(ctx, owner, batchInput{Workflow: workflow})
}

func (q quickInput) expand() (map[string]any, error) {
	y := 1
	if q.Y != nil {
		y = *q.Y
	}
	if q.Kind == "" {
		q.Kind = "line"
	}
	switch q.Kind {
	case "line", "line_symbol", "scatter", "column":
	default:
		return nil, gate.Reject("contract_invalid", "Use line, scatter, line_symbol or column.", "", false, "correct the request fields")
	}
	series := map[string]any{"kind": q.Kind, "x": map[string]int{"index": q.X}, "y": map[string]int{"index": y}}
	panel := map[string]any{"source": "$sheet.ref", "series": []any{series}}
	axes := map[string]any{}
	if q.XTitle != "" {
		axes["x"] = map[string]string{"title": q.XTitle}
	}
	if q.YTitle != "" {
		axes["y"] = map[string]string{"title": q.YTitle}
	}
	if len(axes) > 0 {
		panel["axes"] = axes
	}
	return q.workflow([]any{
		map[string]any{"id": "file", "op": "file", "args": map[string]string{"path": q.CSV}},
		map[string]any{"id": "sheet", "op": "import", "args": map[string]string{"source": "$file.ref"}},
		map[string]any{"id": "figure", "op": "figure", "args": map[string]any{"panels": []any{panel}}},
	}, "")
}
