package compiler

type Resource struct {
	URI  string
	Name string
	Body map[string]any
}

func Resources() []Resource {
	column := map[string]any{"$ref": "#/$defs/column"}
	axis := map[string]any{"$ref": "#/$defs/axis"}
	columnSchema := map[string]any{"oneOf": []any{
		object([]string{"index"}, map[string]any{"index": integer(0, 255)}),
		object([]string{"label"}, map[string]any{"label": text()}),
	}}
	coord := map[string]any{"type": "number", "minimum": -1e100, "maximum": 1e100}
	axisSchema := object(nil, map[string]any{"title": text(), "scale": choice("linear", "log10"), "limits": array(coord, 2, 2)})
	label := object([]string{"text", "x", "y"}, map[string]any{"text": text(), "x": coord, "y": coord})
	series := object([]string{"kind"}, map[string]any{"dashed": map[string]any{"type": "boolean"}, "name": text(), "response": column, "kind": choice(plotKinds()...), "x": column, "y": column, "z": column, "y_error": column, "axis": choice("y", "y2"), "color": map[string]any{"type": "string", "pattern": "^#[a-fA-F0-9]{6}$"}, "opacity": map[string]any{"type": "number", "minimum": 0, "maximum": 1}, "symbol_size_pt": map[string]any{"type": "number", "minimum": 0.1, "maximum": 100}})
	track := object([]string{"source", "columns", "kind", "color"}, map[string]any{
		"source": text(), "columns": array(integer(0, 255), 2, 3), "position": choice("top", "right"), "kind": choice("line", "dashed", "points", "area", "star"), "name": text(), "color": text()})
	panel := object([]string{"source", "series"}, map[string]any{
		"tracks":        array(track, 1, 12),
		"identity_line": map[string]any{"type": "boolean"}, "open_frame": map[string]any{"type": "boolean"}, "scale_title": text(), "legend_position": choice("nw", "ne", "sw", "se"), "legend_size_pt": integer(6, 24),
		"equal_aspect":   map[string]any{"type": "boolean"},
		"inset":          object([]string{"parent", "box"}, map[string]any{"parent": integer(0, 2), "box": array(coord, 4, 4)}),
		"vertical_lines": array(coord, 0, 8), "colormap": choice("viridis", "magma", "inferno", "gray", "blue_white", "diverging"), "levels": array(coord, 2, 32), "source": text(), "series": array(series, 1, 16), "labels": array(label, 0, 16), "legend": map[string]any{"type": "boolean"}, "axes": object(nil, map[string]any{"x": axis, "y": axis, "y2": axis})})
	exportFields := map[string]any{"path": text(), "width": integer(1, 2400), "dpi": integer(72, 1200),
		"overwrite": map[string]any{"type": "boolean"}}
	export := object([]string{"path", "overwrite"}, exportFields)
	figureFields := func() map[string]any {
		return map[string]any{
			"layout":  object([]string{"rows", "cols"}, map[string]any{"rows": integer(1, 2), "cols": integer(1, 2), "shared_x": map[string]any{"type": "boolean"}}),
			"palette": choice("okabe_ito", "npg"), "panels": array(panel, 1, 4), "style": choice("origin_default", "publication"),
		}
	}
	figure := figureFields()
	figure["export"] = export
	figureSchema := object([]string{"panels"}, figure)
	exportStep := map[string]any{"graph_name": text(), "source": text(), "path": text(), "width": integer(1, 2400), "dpi": integer(72, 1200),
		"overwrite": map[string]any{"type": "boolean"}}
	number := map[string]any{"type": "number", "minimum": -1e100, "maximum": 1e100}
	matrix := object(nil, map[string]any{"source": text(), "sha256": map[string]any{"type": "string", "pattern": "^[a-fA-F0-9]{64}$"}, "rows": integer(1, 256), "cols": integer(1, 256),
		"xymap": array(coord, 4, 4), "allow_missing": map[string]any{"type": "boolean"}, "data": array(array(map[string]any{"anyOf": []any{number, map[string]any{"type": "null"}}}, 1, 256), 1, 256)})
	matrix["anyOf"] = []map[string]any{{"required": []string{"source", "sha256"}}, {"required": []string{"data"}}, {"required": []string{"rows", "cols"}}}
	steps := []any{
		stepSchema("file", object([]string{"path"}, map[string]any{"path": text()})),
		stepSchema("import", object([]string{"source"}, map[string]any{
			"source": text(), "csv_options": object(nil, map[string]any{
				"encoding": choice("auto", "utf-8", "gbk"), "skip_records": integer(0, 32),
			}),
		})),
		stepSchema("filter", object([]string{"source", "column", "compare", "threshold"}, map[string]any{
			"source": text(), "column": column, "compare": choice("gt", "ge", "lt", "le", "eq", "ne"), "threshold": number,
		})),
		stepSchema("derive", object([]string{"source", "column", "label", "scale"}, map[string]any{
			"source": text(), "column": column, "label": text(), "scale": number, "offset": number,
		})),
		stepSchema("matrix", matrix),
		stepSchema("figure", object([]string{"panels"}, figureFields())),
		stepSchema("style_graph", object([]string{"source"}, map[string]any{
			"layer": integer(0, 3), "plot": integer(0, 31), "color": map[string]any{"type": "string", "pattern": "^#[a-fA-F0-9]{6}$"}, "opacity": map[string]any{"type": "number", "minimum": 0, "maximum": 1},
			"source": text(), "symbol_size_pt": map[string]any{"type": "number", "minimum": 0.1, "maximum": 100},
			"line_width_pt": map[string]any{"type": "number", "minimum": 0.1, "maximum": 20},
		})),
		stepSchema("export", object([]string{"path", "overwrite"}, exportStep)),
	}
	workflowSchema := object([]string{"steps"}, map[string]any{"steps": array(map[string]any{"oneOf": steps}, 1, maxSteps)})
	for _, schema := range []map[string]any{figureSchema, workflowSchema} {
		schema["$schema"] = "https://json-schema.org/draft/2020-12/schema"
		schema["$defs"] = map[string]any{"axis": axisSchema, "column": columnSchema}
	}
	return []Resource{
		{"origin://contracts/core/native_review", "Native review", map[string]any{
			"input_schema": object([]string{"function", "sources", "purpose", "unknowns"}, map[string]any{
				"function": text(), "sources": array(text(), 0, 8), "args": map[string]any{"type": "object", "additionalProperties": text()}, "columns": array(integer(0, 255), 2, 2), "xy": text(), "template": text(), "handoff": text(), "purpose": text(), "unknowns": text(),
			}),
			"usage":     "Pass native to run_batch alone. dry_run previews exact inputs. Local Windows approval expires in 90s and applies once. Use only in a trusted disposable project. Acceptance stays with the human.",
			"discovery": "lookup_contract query native:NAME, optional native_fields. Daemon needs ORIGIN_MCP_ORIGIN_EXE.",
			"graph":     "Use all current graph refs in sources, or one worksheet ref with xy field and two zero-based columns. args contains declared scalar numbers or enum keys as strings. Native functions can affect other files. Only a single new graph with plots yields a graph ref.",
			"example":   map[string]any{"function": "plot_marginal", "sources": []string{"ref:wks:..."}, "xy": "iy", "columns": []int{0, 1}, "args": map[string]string{"type": "scatter", "top": "hist", "right": "hist"}, "purpose": "Scatter with histograms", "unknowns": "Inspect marginal layers"},
			"template":  "function=template, template=absolute allowed .otpu, sources=[worksheet ref], columns=[0,1], purpose and unknowns. Adds a line to first layer.",
			"manual":    "function=handoff, handoff=new .review.json in allowed roots, sources=[], args={language: python or labtalk, text: proposal}, purpose and unknowns. Never executed. Inspect a human-produced PNG via inspect_visual.",
		}},
		{WorkflowURI, "Origin WorkflowSpec", map[string]any{
			"input_schema": workflowSchema,
			"example":      map[string]any{"steps": []any{map[string]any{"id": "matrix", "op": "matrix", "args": map[string]any{"rows": 2, "cols": 2}}}},
			"usage":        "Pass to run_batch as workflow. Export PNG (width required, optional dpi) or SVG with source or graph_name. OPJU copies the entire project without switching it. Always set overwrite. Sources use an earlier $step_id.ref or a session reference. Indexes are zero-based. Matrix source + sha256 accepts headerless numeric CSV (empty cells require allow_missing); use inspect_state file for digest. Matrix data supports up to 40000 cells within the 1 MiB message limit. Set allow_missing for null and xymap=[xmin,xmax,ymin,ymax]. style_graph accepts page line_width_pt and/or symbol_size_pt, or layer and plot indexes with color and/or opacity. Use plot_metrics.layers for native plot indexes.",
		}},
		{FigureURI, "Origin FigureSpec", map[string]any{
			"input_schema": figureSchema,
			"example": map[string]any{"panels": []any{map[string]any{
				"source": "ref:wks:0123456789abcdef0123456789abcdef", "series": []any{map[string]any{"kind": "line",
					"x": map[string]any{"index": 0}, "y": map[string]any{"index": 1}}},
			}}},
			"usage": "Use compile_figure spec or run_batch figure. Export PNG (width required, optional dpi), SVG or whole-project OPJU. Always set overwrite. Optional tracks bind worksheet refs and zero-based columns, #RRGGBB. Top/right XY line or area shares explicit heatmap/hexbin axes. Omit position for ternary ABC overlays or surface XYZ lines with floor projection. Substitute a live worksheet ref in this session. XY series require x,y. errorbar adds y_error, band adds z (upper Y). Set axis=y2 alongside left series for one dual-Y panel. Use descending limits to reverse. Labels use data coordinates. Matrix heatmaps and contours may share a grid with XY panels. Standalone hexbin/polar use XY, contour/ternary/ternary_contour/scatter_3d/surface_3d use XYZ, matrix_* use a mat ref without columns. ternary_contour needs x,y,z fractions summing to one and response. Color maps accept levels in increasing order. For gridded surfaces prefer matrix_surface. For XY plots set legend=true and name only the series to include. Set legend_position=nw/ne/sw/se. equal_aspect requires explicit linear X/Y bounds. Append inset panels after grid panels with zero-based parent and fractional box=[left,top,width,height]. Use layout.shared_x on a 2x1 stack with identical X bounds.",
		}},
	}
}

func stepSchema(op string, args any) map[string]any {
	return object([]string{"id", "op", "args"}, map[string]any{
		"id": map[string]any{"type": "string", "pattern": "^[A-Za-z][A-Za-z0-9_-]{0,31}$"},
		"op": map[string]any{"const": op}, "args": args,
	})
}

func object(required []string, fields map[string]any) map[string]any {
	return map[string]any{"type": "object", "required": required, "properties": fields, "additionalProperties": false}
}

func integer(minimum, maximum int) map[string]any {
	return map[string]any{"type": "integer", "minimum": minimum, "maximum": maximum}
}

func array(items any, minItems, maxItems int) map[string]any {
	return map[string]any{"type": "array", "items": items, "minItems": minItems, "maxItems": maxItems}
}

func text() map[string]any {
	return map[string]any{"type": "string", "minLength": 1}
}

func choice(values ...string) map[string]any {
	return map[string]any{"type": "string", "enum": values}
}
