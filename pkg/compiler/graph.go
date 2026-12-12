package compiler

import (
	"errors"
	"math"
	"regexp"
	"strings"
)

var palettes = map[string][]string{
	"":          nil,
	"okabe_ito": {"#0072B2", "#D55E00", "#009E73", "#CC79A7", "#E69F00", "#56B4E9", "#F0E442", "#000000"},
	"npg":       {"#E64B35", "#4DBBD5", "#00A087", "#3C5488", "#F39B7F", "#8491B4", "#91D1C2", "#DC0000", "#7E6148", "#B09C85"},
}
var rgb = regexp.MustCompile("^#[a-fA-F0-9]{6}$")
var xyKinds = []string{"line", "line_symbol", "scatter", "column", "area", "errorbar", "band"}
var xyzKinds = []string{"contour", "ternary", "ternary_contour", "scatter_3d", "surface_3d"}
var matrixKinds = []string{"matrix_heatmap", "matrix_contour", "matrix_surface"}

func plotKinds() []string {
	return append(append(append([]string{"hexbin", "polar"}, xyKinds...), xyzKinds...), matrixKinds...)
}

func graphText(s string) bool {
	// Permit literal percentages but no Origin variable substitutions.
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+1 < len(s) && !strings.ContainsRune(" )],./:–-", rune(s[i+1])) {
			return false
		}
	}
	return len(s) <= 80 && labelValid(strings.ReplaceAll(s, "%", "0"))
}

func (p Panel) validate(count int, palette []string) (string, error) {
	if len(p.Series) < 1 || len(p.Series) > 16 || len(p.Labels) > 16 {
		return "", errors.New("expected 1–16 series and at most 16 labels")
	}
	if !oneOf(p.LegendPosition, "", "nw", "ne", "sw", "se") || p.LegendSize != 0 && (p.LegendSize < 6 || p.LegendSize > 24) {
		return "", errors.New("invalid legend position or size")
	}
	if len(p.Guides) > 8 || len(p.Levels) > 32 || len(p.Levels) == 1 {
		return "", errors.New("expected up to 8 guides and 2–32 color levels")
	}
	for i, v := range p.Levels {
		if !finite(&v) || i > 0 && v <= p.Levels[i-1] {
			return "", errors.New("levels must increase")
		}
	}
	for _, v := range p.Guides {
		if !finite(&v) || p.Axes["x"].Scale == "log10" && v <= 0 {
			return "", errors.New("invalid guide")
		}
	}
	if p.Equal {
		for _, k := range []string{"x", "y"} {
			if p.Axes[k].Scale == "log10" || len(p.Axes[k].Limits) != 2 {
				return "", errors.New("equal_aspect needs linear axes with explicit limits")
			}
		}
	}
	kind := "wks"
	left, right := false, false
	for i := range p.Series {
		s := &p.Series[i]
		if p.IdentityLine && s.Kind != "hexbin" {
			return "", errors.New("identity_line requires hexbin")
		}
		if s.Dashed && !oneOf(s.Kind, "line", "line_symbol") || p.OpenFrame && !oneOf(s.Kind, xyKinds...) {
			return "", errors.New("invalid dashed line or open frame")
		}
		if p.ScaleTitle != "" && (!graphText(p.ScaleTitle) || strings.Contains(p.ScaleTitle, "\\") || !oneOf(s.Kind, "hexbin", "ternary_contour", "matrix_heatmap", "matrix_contour", "contour")) {
			return "", errors.New("invalid scale title")
		}
		if s.Name != "" && (!graphText(s.Name) || strings.ContainsAny(s.Name, "\\(){}") || len(s.Name) > 48) {
			return "", errors.New("invalid legend entry")
		}
		if (s.Kind == "ternary_contour") != (s.Response != nil) {
			return "", errors.New("ternary_contour requires three composition columns and a distinct response column")
		}
		if !oneOf(p.Colormap, "", "viridis", "magma", "inferno", "gray", "blue_white", "diverging") || (p.Colormap != "" || len(p.Levels) > 0) && !oneOf(s.Kind, "hexbin", "contour", "ternary_contour", "matrix_heatmap", "matrix_contour") {
			return "", errors.New("invalid color scale for this plot")
		}
		matrix, xyz := oneOf(s.Kind, matrixKinds...), oneOf(s.Kind, xyzKinds...)
		if !oneOf(s.Kind, plotKinds()...) {
			return "", errors.New("unsupported series kind")
		}
		xy := oneOf(s.Kind, xyKinds...)
		cartesianMatrix := oneOf(s.Kind, "matrix_heatmap", "matrix_contour")
		if count > 1 && !xy && !cartesianMatrix {
			return "", errors.New("this native template owns a whole page")
		}
		if !xy {
			if len(p.Series) != 1 || s.Axis != "" || p.Legend != nil || s.Name != "" || p.LegendPosition != "" || p.LegendSize != 0 || len(p.Guides) > 0 || s.Color != "" || s.Opacity != nil || s.SymbolSize != nil {
				return "", errors.New("native layer requires one series without XY styling")
			}
			if len(p.Axes) > 0 && !cartesianMatrix && s.Kind != "hexbin" || len(p.Labels) > 0 && s.Kind != "hexbin" {
				return "", errors.New("unsupported axes or annotations for this coordinate system")
			}
		}
		if matrix {
			kind = "mat"
		}
		if (s.X == nil) != matrix || (s.Y == nil) != matrix || (s.Z != nil) != (xyz || s.Kind == "band") || (s.YError != nil) != (s.Kind == "errorbar") {
			return "", errors.New("expected XY, XYZ (including band upper bound), XY with y_error, or matrix without columns")
		}
		cols := []*Column{s.X, s.Y, s.Z, s.YError, s.Response}
		for j, v := range cols {
			if v == nil {
				continue
			}
			if !v.valid() {
				return "", errors.New("invalid column")
			}
			for _, u := range cols[:j] {
				if u != nil && u.same(*v) {
					return "", errors.New("columns must be distinct")
				}
			}
		}
		if !oneOf(s.Axis, "", "y", "y2") {
			return "", errors.New("invalid axis")
		}
		if s.Axis == "y2" {
			right = true
		} else {
			left = true
		}
		if xy && s.Color == "" && len(palette) > 0 {
			s.Color = palette[i%len(palette)]
		}
		if !validPaint(s.Color, s.Opacity) || s.SymbolSize != nil && (!oneOf(s.Kind, "scatter", "line_symbol") || !boundedPoints(s.SymbolSize, 100)) {
			return "", errors.New("invalid series color, opacity or symbol size")
		}
	}
	if right && (!left || count != 1 || p.Equal || p.OpenFrame) {
		return "", errors.New("dual Y requires a single panel and both axes")
	}
	for name, a := range p.Axes {
		if !oneOf(name, "x", "y", "y2") || name == "y2" && !right || !oneOf(a.Scale, "", "linear", "log10") || a.Title != "" && (!graphText(a.Title) || strings.Contains(a.Title, "\\")) {
			return "", errors.New("invalid axis or title")
		}
		if r := a.Limits; r != nil && (len(r) != 2 || math.Abs(r[0]) > 1e100 || math.Abs(r[1]) > 1e100 || r[0] == r[1] || a.Scale == "log10" && math.Min(r[0], r[1]) <= 0) {
			return "", errors.New("invalid axis limits")
		}
	}
	for _, l := range p.Labels {
		if !graphText(l.Text) || strings.Contains(l.Text, "\\") || !finite(l.X) || !finite(l.Y) {
			return "", errors.New("invalid text or label coordinates")
		}
	}
	return kind, nil
}

// PlotMapping links catalog concepts to the current schema, never to arbitrary Bridge methods.
func PlotMapping(name string) string {
	if strings.HasPrefix(name, "plot_") {
		kind := strings.TrimPrefix(name, "plot_")
		switch kind {
		case "3d_surface":
			kind = "surface_3d"
		case "3d_scatter":
			kind = "scatter_3d"
		case "matrix_3d_surface":
			kind = "matrix_surface"
		case "fill_area":
			kind = "band"
		case "heatmap":
			kind = "contour"
		case "polar_xr_ytheta":
			kind = "polar"
		}
		if oneOf(kind, plotKinds()...) {
			return "panels[].series[].kind=" + kind
		}
	}
	return map[string]string{
		"plot_dual_y":         "one panel with series on y and y2",
		"add_graph_label":     "panels[].labels",
		"set_axis":            "panels[].axes",
		"format_legend":       "legend, legend_position, legend_size_pt, series[].name",
		"palette_catalog":     "palette: okabe_ito or npg; panel colormap and levels",
		"set_plot_style":      "series color, opacity, symbol_size_pt",
		"arrange_layers":      "layout.rows and layout.cols",
		"execute_figure_spec": "run_batch.figure",
	}[name]
}

func validPaint(color string, opacity *float64) bool {
	return (color == "" || rgb.MatchString(color)) && (opacity == nil || finite(opacity) && *opacity >= 0 && *opacity <= 1)
}
