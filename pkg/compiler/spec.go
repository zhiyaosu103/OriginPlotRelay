package compiler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"strings"

	"origin-mcp/pkg/csvprep"
	"origin-mcp/pkg/state"
)

const (
	WorkflowURI           = "origin://contracts/core/workflow_spec"
	FigureURI             = "origin://contracts/plot/figure_spec"
	Capability            = "l2_workflow"
	NativeGraphCapability = "l2_native_graph_v3"
	MatrixJSONCapability  = "l2_matrix_json"
	maxSteps              = 32
)

type WorkflowSpec struct {
	Steps []Step `json:"steps"`
}

type Step struct {
	ID   string          `json:"id"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args"`
}

type FigureSpec struct {
	Layout  *Layout `json:"layout,omitempty"`
	Panels  []Panel `json:"panels"`
	Palette string  `json:"palette,omitempty"`
	Style   string  `json:"style,omitempty"`
	Export  *Export `json:"export,omitempty"`
}

type Layout struct {
	SharedX bool `json:"shared_x,omitempty"`
	Rows    int  `json:"rows"`
	Cols    int  `json:"cols"`
}

type graphStyle struct {
	SymbolSize *float64 `json:"symbol_size_pt,omitempty"`
	LineWidth  *float64 `json:"line_width_pt,omitempty"`
}

type publicationStyle struct {
	graphStyle
	FontFamily    string `json:"font_family"`
	AxisTitleSize int    `json:"axis_title_size_pt"`
	TickLabelSize int    `json:"tick_label_size_pt"`
	HideLegend    bool   `json:"hide_legend"`
}

func boundedPoints(value *float64, maximum float64) bool {
	return value == nil || finite(value) && *value >= 0.1 && *value <= maximum
}

type Column struct {
	Index *int   `json:"index,omitempty"`
	Label string `json:"label,omitempty"`
}

type Axis struct {
	Title  string    `json:"title,omitempty"`
	Scale  string    `json:"scale,omitempty"`
	Limits []float64 `json:"limits,omitempty"`
}
type Label struct {
	Text string   `json:"text"`
	X    *float64 `json:"x"`
	Y    *float64 `json:"y"`
}
type Inset struct {
	Parent int       `json:"parent"`
	Box    []float64 `json:"box"`
}

// Track binds an independent worksheet to the panel's coordinates or a shared edge.
type Track struct {
	Source   string `json:"source"`
	Columns  []int  `json:"columns"`
	Position string `json:"position,omitempty"`
	Kind     string `json:"kind"`
	Color    string `json:"color"`
	Name     string `json:"name,omitempty"`
}
type Panel struct {
	Tracks         []Track         `json:"tracks,omitempty"`
	IdentityLine   bool            `json:"identity_line,omitempty"`
	OpenFrame      bool            `json:"open_frame,omitempty"`
	ScaleTitle     string          `json:"scale_title,omitempty"`
	Inset          *Inset          `json:"inset,omitempty"`
	Equal          bool            `json:"equal_aspect,omitempty"`
	LegendPosition string          `json:"legend_position,omitempty"`
	LegendSize     int             `json:"legend_size_pt,omitempty"`
	Colormap       string          `json:"colormap,omitempty"`
	Levels         []float64       `json:"levels,omitempty"`
	Guides         []float64       `json:"vertical_lines,omitempty"`
	Source         string          `json:"source"`
	Series         []Series        `json:"series"`
	Axes           map[string]Axis `json:"axes,omitempty"`
	Labels         []Label         `json:"labels,omitempty"`
	Legend         *bool           `json:"legend,omitempty"`
}
type Series struct {
	Dashed     bool     `json:"dashed,omitempty"`
	Name       string   `json:"name,omitempty"`
	Response   *Column  `json:"response,omitempty"`
	Kind       string   `json:"kind"`
	X          *Column  `json:"x,omitempty"`
	Y          *Column  `json:"y,omitempty"`
	Z          *Column  `json:"z,omitempty"`
	YError     *Column  `json:"y_error,omitempty"`
	Axis       string   `json:"axis,omitempty"`
	Color      string   `json:"color,omitempty"`
	Opacity    *float64 `json:"opacity,omitempty"`
	SymbolSize *float64 `json:"symbol_size_pt,omitempty"`
}
type Export struct {
	Path      string `json:"path"`
	Width     int    `json:"width,omitempty"`
	DPI       int    `json:"dpi,omitempty"`
	Overwrite *bool  `json:"overwrite"`
}

type Instruction struct {
	ID     string         `json:"step_id"`
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

type PlannedStep struct {
	ID       string `json:"id"`
	Action   string `json:"op"`
	Produces string `json:"produces"`
}

type Plan struct {
	Instructions          []Instruction
	Steps                 []PlannedStep
	References            []state.Reference
	CSVImports            []CSVImport
	NativeGraph           bool
	Composite             bool
	Tracks                bool
	MatrixJSON            bool
	PNG, SVG, ProjectCopy bool
	Figure                *WorkflowSpec
}

type CSVImport struct {
	Index   int
	Path    string
	Options csvprep.Options
}

type Policy struct {
	CSV    func(string) (string, error)
	Output func(string, bool) (string, error)
	Lookup func(string) (state.Reference, bool)
}

type ValidationError struct {
	Index   int
	Message string
	Cause   error
}

func (e *ValidationError) Error() string { return e.Message }
func (e *ValidationError) Unwrap() error { return e.Cause }

type compileState struct {
	policy  Policy
	seen    map[string]string
	plan    Plan
	outputs map[string]bool
}

var (
	stepName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)
	fromStep = regexp.MustCompile(`^\$([A-Za-z][A-Za-z0-9_-]{0,31})\.ref$`)
)

func Compile(raw json.RawMessage, policy Policy) (Plan, error) {
	spec, err := decode[WorkflowSpec](raw)
	if err != nil {
		return Plan{}, &ValidationError{-1, err.Error(), err}
	}
	if len(spec.Steps) == 0 || len(spec.Steps) > maxSteps {
		return Plan{}, &ValidationError{-1, "workflow requires 1 to 32 steps", nil}
	}
	c := compileState{policy: policy, seen: make(map[string]string), outputs: make(map[string]bool)}
	for i, step := range spec.Steps {
		if !stepName.MatchString(step.ID) || c.seen[step.ID] != "" {
			return Plan{}, &ValidationError{i, "step IDs must be unique identifiers", nil}
		}
		params, kind, err := c.step(step)
		if err != nil {
			return Plan{}, &ValidationError{i, err.Error(), err}
		}
		c.seen[step.ID] = kind
		params["op"] = step.Op
		c.plan.Instructions = append(c.plan.Instructions, Instruction{step.ID, "l2_step", params})
		c.plan.Steps = append(c.plan.Steps, PlannedStep{step.ID, step.Op, kind})
	}
	return c.plan, nil
}

func CompileFigure(raw json.RawMessage, policy Policy) (Plan, error) {
	spec, err := decode[FigureSpec](raw)
	if err != nil {
		return Plan{}, &ValidationError{-1, err.Error(), err}
	}
	render := spec
	render.Export = nil
	payload, err := json.Marshal(render)
	if err != nil {
		return Plan{}, err
	}
	workflow := WorkflowSpec{Steps: []Step{{"figure", "figure", payload}}}
	if spec.Export != nil {
		payload, err = json.Marshal(struct {
			Source string `json:"source"`
			Export
		}{"$figure.ref", *spec.Export})
		if err != nil {
			return Plan{}, err
		}
		workflow.Steps = append(workflow.Steps, Step{"export", "export", payload})
	}
	payload, err = json.Marshal(workflow)
	if err != nil {
		return Plan{}, err
	}
	plan, err := Compile(payload, policy)
	if err == nil {
		plan.Figure = &workflow
	}
	return plan, err
}

func (c *compileState) step(s Step) (map[string]any, string, error) {
	switch s.Op {
	case "file":
		a, err := decode[struct {
			Path string `json:"path"`
		}](s.Args)
		if err != nil {
			return nil, "", err
		}
		path, err := c.policy.CSV(a.Path)
		return map[string]any{"path": path}, "file", err
	case "import":
		a, err := decode[struct {
			Source  string          `json:"source"`
			Options csvprep.Options `json:"csv_options,omitempty"`
		}](s.Args)
		if err != nil {
			return nil, "", err
		}
		if err := a.Options.Validate(); err != nil {
			return nil, "", err
		}
		ref, err := c.target(a.Source, "file")
		if err != nil {
			return nil, "", err
		}
		path := c.filePath(ref)
		c.plan.CSVImports = append(c.plan.CSVImports, CSVImport{len(c.plan.Instructions), path, a.Options})
		return map[string]any{"source": ref}, "wks", nil
	case "filter":
		a, err := decode[struct {
			Source    string   `json:"source"`
			Column    Column   `json:"column"`
			Compare   string   `json:"compare"`
			Threshold *float64 `json:"threshold"`
		}](s.Args)
		if err != nil {
			return nil, "", err
		}
		if !a.Column.valid() || !oneOf(a.Compare, "gt", "ge", "lt", "le", "eq", "ne") || !finite(a.Threshold) {
			return nil, "", errors.New("filter requires a valid column, comparison and finite threshold")
		}
		ref, err := c.target(a.Source, "wks")
		return map[string]any{"source": ref, "column": a.Column, "compare": a.Compare, "threshold": *a.Threshold}, "wks", err
	case "derive":
		a, err := decode[struct {
			Source string   `json:"source"`
			Column Column   `json:"column"`
			Label  string   `json:"label"`
			Scale  *float64 `json:"scale"`
			Offset float64  `json:"offset,omitempty"`
		}](s.Args)
		if err != nil {
			return nil, "", err
		}
		if !a.Column.valid() || !labelValid(a.Label) || !finite(a.Scale) || !finite(&a.Offset) {
			return nil, "", errors.New("derive requires a valid column, output label and finite affine coefficients")
		}
		ref, err := c.target(a.Source, "wks")
		return map[string]any{"source": ref, "column": a.Column, "label": a.Label, "scale": *a.Scale, "offset": a.Offset}, "wks", err
	case "matrix":
		a, err := decode[struct {
			Rows   int          `json:"rows"`
			Cols   int          `json:"cols"`
			XYMap  []float64    `json:"xymap,omitempty"`
			Mask   bool         `json:"allow_missing,omitempty"`
			Data   [][]*float64 `json:"data,omitempty"`
			Source string       `json:"source,omitempty"`
			SHA256 string       `json:"sha256,omitempty"`
		}](s.Args)
		if err != nil {
			return nil, "", err
		}
		if a.Source != "" {
			if a.Data != nil || len(a.SHA256) != 64 {
				return nil, "", errors.New("matrix file needs sha256 and excludes data")
			}
			ref, err := c.target(a.Source, "file")
			if err != nil {
				return nil, "", err
			}
			a.Data, err = readMatrixCSV(c.filePath(ref), a.SHA256, a.Mask)
			if err != nil {
				return nil, "", err
			}
		} else if a.SHA256 != "" {
			return nil, "", errors.New("sha256 requires source")
		}
		if a.Data != nil {
			if len(a.Data) == 0 || len(a.Data[0]) == 0 || a.Rows != 0 && a.Rows != len(a.Data) ||
				a.Cols != 0 && a.Cols != len(a.Data[0]) {
				return nil, "", errors.New("matrix data does not match its dimensions")
			}
			a.Rows, a.Cols = len(a.Data), len(a.Data[0])
			for _, row := range a.Data {
				if len(row) != a.Cols {
					return nil, "", errors.New("matrix data must be rectangular")
				}
				for _, value := range row {
					if !(a.Mask && value == nil) && !finite(value) {
						return nil, "", errors.New("matrix data must contain finite numbers")
					}
				}
			}
		}
		if a.Rows < 1 || a.Rows > 256 || a.Cols < 1 || a.Cols > 256 || a.Rows*a.Cols > 40000 {
			return nil, "", errors.New("matrix requires at most 40000 cells and 256 rows or columns")
		}
		params := map[string]any{"rows": a.Rows, "cols": a.Cols, "allow_missing": a.Mask}
		if m := a.XYMap; m != nil {
			if len(m) != 4 || m[0] >= m[1] || m[2] >= m[3] {
				return nil, "", errors.New("xymap requires increasing X and Y bounds")
			}
			for _, v := range m {
				if !finite(&v) {
					return nil, "", errors.New("invalid matrix bounds")
				}
			}
			params["xymap"] = m
		}
		if a.Data != nil {
			params["data"] = a.Data
			c.plan.MatrixJSON = true
		}
		return params, "mat", nil
	case "figure":
		a, err := decode[FigureSpec](s.Args)
		if err != nil {
			return nil, "", err
		}
		args, err := c.figure(a)
		return args, "graph", err
	case "style_graph":
		a, err := decode[struct {
			Source  string   `json:"source"`
			Layer   *int     `json:"layer,omitempty"`
			Plot    *int     `json:"plot,omitempty"`
			Color   string   `json:"color,omitempty"`
			Opacity *float64 `json:"opacity,omitempty"`
			graphStyle
		}](s.Args)
		if err != nil {
			return nil, "", err
		}
		source, err := c.target(a.Source, "graph")
		if err != nil {
			return nil, "", err
		}
		c.plan.NativeGraph = true
		if a.Layer != nil || a.Plot != nil || a.Color != "" || a.Opacity != nil {
			if a.Layer == nil || a.Plot == nil || *a.Layer < 0 || *a.Layer > 3 || *a.Plot < 0 || *a.Plot > 31 || a.LineWidth != nil || a.SymbolSize != nil || a.Color == "" && a.Opacity == nil || !validPaint(a.Color, a.Opacity) {
				return nil, "", errors.New("targeted style_graph requires layer, plot and color or opacity only")
			}
			return map[string]any{"source": source, "layer": *a.Layer, "plot": *a.Plot, "color": a.Color, "opacity": a.Opacity}, "graph", nil
		}
		if a.SymbolSize == nil && a.LineWidth == nil || !boundedPoints(a.SymbolSize, 100) || !boundedPoints(a.LineWidth, 20) {
			return nil, "", errors.New("page style_graph requires symbol_size_pt (0.1–100) or line_width_pt (0.1–20)")
		}
		return map[string]any{"source": source, "style": a.graphStyle}, "graph", nil
	case "export":
		a, err := decode[struct {
			Source    string `json:"source"`
			GraphName string `json:"graph_name"`
			Export
		}](s.Args)
		if err != nil {
			return nil, "", err
		}
		return c.export(a.Source, a.GraphName, a.Export)
	default:
		return nil, "", fmt.Errorf("unsupported workflow operation %q", s.Op)
	}
}

func (c *compileState) figure(a FigureSpec) (map[string]any, error) {
	if a.Export != nil {
		return nil, errors.New("use a separate export step inside a WorkflowSpec")
	}
	layout := Layout{Rows: 1, Cols: 1}
	if a.Layout != nil {
		layout = *a.Layout
	}
	cells := layout.Rows * layout.Cols
	if len(a.Panels) > 4 || len(a.Panels) < cells {
		return nil, errors.New("expected main panels followed by optional insets, up to four layers")
	}
	if layout.SharedX {
		if layout.Rows != 2 || layout.Cols != 1 || len(a.Panels) < 2 {
			return nil, errors.New("shared_x needs a two-row stack")
		}
		x, y := a.Panels[0].Axes["x"], a.Panels[1].Axes["x"]
		if len(x.Limits) != 2 || len(y.Limits) != 2 || x.Scale != y.Scale || x.Limits[0] != y.Limits[0] || x.Limits[1] != y.Limits[1] || a.Panels[0].Equal || a.Panels[1].Equal {
			return nil, errors.New("shared_x requires matching explicit X limits and scales without equal_aspect")
		}
	}
	if layout.Rows < 1 || layout.Rows > 2 || layout.Cols < 1 || layout.Cols > 2 {
		return nil, errors.New("figure requires one panel per cell in a grid no larger than 2×2")
	}
	if !oneOf(a.Style, "", "origin_default", "publication") {
		return nil, errors.New("unsupported style preset")
	}
	palette, ok := palettes[a.Palette]
	if !ok {
		return nil, errors.New("unknown palette")
	}
	c.plan.NativeGraph = true
	panels := make([]map[string]any, 0, len(a.Panels))
	for i, p := range a.Panels {
		if (i >= cells) != (p.Inset != nil) {
			return nil, errors.New("insets must follow the layout grid")
		}
		if ins := p.Inset; ins != nil {
			b := ins.Box
			if ins.Parent < 0 || ins.Parent >= cells || len(b) != 4 || b[0] < 0 || b[1] < 0 || b[2] < 0.15 || b[3] < 0.15 || b[0]+b[2] > 1 || b[1]+b[3] > 1 {
				return nil, errors.New("inset requires a main parent and normalized left, top, width, height inside it")
			}
		}
		kind, err := p.validate(len(a.Panels), palette)
		if err != nil {
			return nil, fmt.Errorf("panel %d: %w", i, err)
		}
		if kind == "mat" && len(a.Panels) > 1 {
			c.plan.Composite = true
		}
		source, err := c.target(p.Source, kind)
		if err != nil {
			return nil, fmt.Errorf("panel %d: %w", i, err)
		}
		var tracks []map[string]any
		if len(p.Tracks) > 0 {
			if len(p.Tracks) > 12 || len(a.Panels) != 1 || len(p.Series) != 1 {
				return nil, errors.New("tracks need one native layer and at most 12 bindings")
			}
			base := p.Series[0].Kind
			edges := map[string]bool{}
			for _, t := range p.Tracks {
				if !rgb.MatchString(t.Color) || t.Name != "" && (!graphText(t.Name) || strings.ContainsAny(t.Name, "\\(){}") || len(t.Name) > 32) {
					return nil, errors.New("invalid track style")
				}
				columns := 2
				switch t.Position {
				case "top", "right":
					if edges[t.Position] || !oneOf(base, "matrix_heatmap", "matrix_contour", "hexbin") || !oneOf(t.Kind, "line", "area") || len(p.Axes["x"].Limits) != 2 || len(p.Axes["y"].Limits) != 2 || p.Axes["x"].Scale == "log10" || p.Axes["y"].Scale == "log10" {
						return nil, errors.New("edge needs unique position and explicit linear limits")
					}
					edges[t.Position] = true
				case "":
					columns = 3
					if !oneOf(base, "matrix_surface", "ternary_contour") || !oneOf(t.Kind, "line", "dashed", "points", "star", "area") || base == "matrix_surface" && t.Kind != "line" {
						return nil, errors.New("incompatible overlay")
					}
				default:
					return nil, errors.New("unknown track position")
				}
				if len(t.Columns) != columns {
					return nil, errors.New("track column count mismatch")
				}
				used := map[int]bool{}
				for _, j := range t.Columns {
					if j < 0 || j >= 256 || used[j] {
						return nil, errors.New("invalid track columns")
					}
					used[j] = true
				}
				obj, err := c.target(t.Source, "wks")
				if err != nil {
					return nil, err
				}
				tracks = append(tracks, map[string]any{"source": obj, "columns": t.Columns, "kind": t.Kind, "position": t.Position, "color": t.Color, "name": t.Name})
			}
			c.plan.Tracks = true
		}
		panels = append(panels, map[string]any{"tracks": tracks, "source": source, "series": p.Series, "axes": p.Axes, "labels": p.Labels, "identity_line": p.IdentityLine, "legend": p.Legend, "open_frame": p.OpenFrame, "scale_title": p.ScaleTitle, "legend_position": p.LegendPosition, "legend_size_pt": p.LegendSize, "equal_aspect": p.Equal, "inset": p.Inset, "colormap": p.Colormap, "levels": p.Levels, "vertical_lines": p.Guides})
	}
	params := map[string]any{"layout": layout, "panels": panels}
	if a.Style == "publication" {
		symbolSize, lineWidth := 4.5, 1.2
		params["style"] = publicationStyle{graphStyle{&symbolSize, &lineWidth}, "Arial", 9, 8, true}
		c.plan.NativeGraph = true
	}
	return params, nil
}

var graphName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)

func (c *compileState) export(source, name string, a Export) (map[string]any, string, error) {
	if a.Overwrite == nil {
		return nil, "", errors.New("export requires an explicit overwrite flag")
	}
	ext := strings.ToLower(filepath.Ext(a.Path))
	params := map[string]any{"overwrite": *a.Overwrite}
	if ext != ".png" && (a.Width != 0 || a.DPI != 0) {
		return nil, "", errors.New("only PNG accepts width and dpi")
	}
	switch ext {
	case ".png":
		c.plan.PNG = true
		if a.Width < 1 || a.Width > 2400 || a.DPI != 0 && (a.DPI < 72 || a.DPI > 1200) {
			return nil, "", errors.New("PNG requires width 1-2400 and optional DPI 72-1200")
		}
		params["width"], params["dpi"] = a.Width, a.DPI
	case ".svg":
		c.plan.SVG = true
	case ".opju":
		c.plan.ProjectCopy = true
	default:
		return nil, "", errors.New("choose .png, .svg or .opju")
	}
	if source != "" && name == "" {
		graph, err := c.target(source, "graph")
		if err != nil {
			return nil, "", err
		}
		params["source"] = graph
	} else if name != "" && graphName.MatchString(name) && source == "" && ext != ".opju" {
		params["graph_name"] = name
	} else if source != "" || name != "" || ext != ".opju" {
		return nil, "", errors.New("PNG/SVG need one graph source or short name; OPJU saves the whole project")
	}
	path, err := c.policy.Output(a.Path, *a.Overwrite)
	if err != nil {
		return nil, "", err
	}
	key := strings.ToLower(path)
	if c.outputs[key] {
		return nil, "", errors.New("export target appears more than once in this workflow")
	}
	c.outputs[key] = true
	if !strings.EqualFold(filepath.Ext(path), ext) {
		return nil, "", errors.New("resolved output format changed")
	}
	params["path"] = path
	return params, "artifact", nil
}

func (c *compileState) target(id, kind string) (any, error) {
	if match := fromStep.FindStringSubmatch(id); match != nil {
		if c.seen[match[1]] != kind {
			return nil, fmt.Errorf("%q must reference an earlier %s step", id, kind)
		}
		return id, nil
	}
	ref, ok := c.policy.Lookup(id)
	if !ok || ref.Target.Kind != kind {
		return nil, fmt.Errorf("expected a %s reference owned by this session", kind)
	}
	if kind == "file" {
		path, err := c.policy.CSV(ref.Target.Path)
		if err != nil {
			return nil, err
		}
		ref.Target.Path = path
	}
	c.plan.References = append(c.plan.References, ref)
	return ref.Target, nil
}

func decode[T any](raw json.RawMessage) (T, error) {
	var value T
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return value, errors.New("expected a JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, fmt.Errorf("invalid specification: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return value, errors.New("expected one JSON object")
	}
	return value, nil
}

func (c Column) valid() bool {
	if c.Index != nil {
		return c.Label == "" && *c.Index >= 0 && *c.Index < 256
	}
	return labelValid(c.Label)
}

func (c Column) same(other Column) bool {
	if c.Index != nil && other.Index != nil {
		return *c.Index == *other.Index
	}
	return c.Index == nil && other.Index == nil && c.Label == other.Label
}

func labelValid(label string) bool {
	return strings.TrimSpace(label) == label && len(label) >= 1 && len(label) <= 80 && !strings.ContainsAny(label, ";\r\n\x00%$")
}

func finite(x *float64) bool {
	return x != nil && math.Abs(*x) <= 1e100
}

func oneOf(value string, values ...string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
