from __future__ import annotations

import math
import hashlib
import json
import time
import operator
import re
import struct
import zlib
from pathlib import Path

from server import BridgeError
from native_origin import apply_style, graph_metrics, set_matrix_missing, write_matrix_json

L2_OPERATIONS = {"file", "import", "filter", "derive", "matrix", "figure", "style_graph", "export", "slice"}
PLOT_TYPES = {
    "line": 200,
    "line_symbol": 202,
    "scatter": 201,
    "errorbar": 202,
    "column": 203,
    "area": 204,
    "band": 200,
}
SPECIAL = {
    "contour": ("TriContour", 243),
    "ternary": ("Ternary", 245),
    "ternary_contour": ("TernaryContour", 185),
    "polar": ("PolarXrYTheta", 186),
    "scatter_3d": ("gl3d", 240),
    "surface_3d": ("glmesh", 242),
    "matrix_heatmap": ("HeatMap", 105),
    "matrix_contour": ("Contour", 226),
    "matrix_surface": ("glmesh", 103),
}
COMPARE = {
    "gt": operator.gt,
    "ge": operator.ge,
    "lt": operator.lt,
    "le": operator.le,
    "eq": operator.eq,
    "ne": operator.ne,
}
MATRIX_TRANSFORMS = {
    "transpose": "matrix -t;",
    "rotate_90": "matrix -c r;",
    "flip_horizontal": "matrix -c h;",
    "flip_vertical": "matrix -c v;",
}


def ready_source(ops, source, kind):
    if not isinstance(source, dict) or source.get("kind") != kind:
        raise BridgeError("invalid_request", f"Expected a {kind} reference.")
    if kind in {"wks", "mat", "graph"} and source.get("project") != ops.project_id:
        raise BridgeError("stale_reference", "The Origin project has changed.", "obtain a fresh reference")
    return source


def get_sheet(ops, source, kind):
    source = ready_source(ops, source, kind)
    book = ops.origin.find_book("m" if kind == "mat" else "w", source["book"])
    number = source.get("sheet")
    if book is None or type(number) is not int or not 1 <= number <= len(book):
        raise BridgeError("object_not_found", "The referenced sheet is unavailable.", "inspect the current project")
    sheet = book[number - 1]
    if source.get("sheet_name") and sheet.name != source["sheet_name"]:
        raise BridgeError("stale_reference", "The original sheet was moved or renamed.")
    return sheet


def sheet_ref(ops, sheet, kind="wks"):
    rows, cols = sheet.shape
    return {
        "kind": kind,
        "book": sheet.get_book().name,
        "sheet": sheet.index() + 1,
        "sheet_name": sheet.name,
        "project": ops.project_id,
        "rows": sheet.rows if kind == "wks" else rows,
        "cols": cols,
    }


def column_index(sheet, column):
    index = column.get("index")
    if index is not None:
        if type(index) is int and 0 <= index < sheet.cols:
            return index
    else:
        matches = [index for index, label in enumerate(sheet.get_labels()) if label == column.get("label")]
        if len(matches) == 1:
            return matches[0]
    raise BridgeError(
        "column_not_found", "Column is absent or ambiguous.", "check the worksheet labels or use a zero-based index"
    )


def numeric(value):
    return type(value) in (float, int) and math.isfinite(value)


def bounded_worksheet(ops, params):
    sheet = get_sheet(ops, params["source"], "wks")
    if not 1 <= sheet.rows <= 100_000 or not 1 <= sheet.cols <= 256 or sheet.rows * sheet.cols > 1_000_000:
        raise BridgeError("size_limit", "Worksheet exceeds the synchronous bounds.", "narrow the source data")
    return sheet, column_index(sheet, params["column"])


def filter_rows(ops, params):
    sheet, index = bounded_worksheet(ops, params)
    compare = COMPARE[params["compare"]]
    selected = [
        i
        for i, value in enumerate(sheet.to_list(index)[: sheet.rows])
        if numeric(value) and compare(value, params["threshold"])
    ]
    if not selected:
        raise BridgeError("empty_filter", "The filter selected zero rows.", "check the filter threshold")
    dest = ops.origin.new_sheet("w", lname="Workflow Filter")
    for col in range(sheet.cols):
        data = sheet.to_list(col)
        dest.from_list(col, [data[i] if i < len(data) else None for i in selected], lname=sheet.get_label(col))
    return sheet_ref(ops, dest)


def derive_column(ops, params):
    sheet, index = bounded_worksheet(ops, params)
    if sheet.cols == 256 or params["label"] in sheet.get_labels():
        raise BridgeError("column_conflict", "The derived column cannot be appended.", "choose a new output label")
    result = []
    for value in sheet.to_list(index)[: sheet.rows]:
        derived = value * params["scale"] + params["offset"] if numeric(value) else None
        if derived is not None and not numeric(derived):
            raise BridgeError("invalid_request", "Derived column contains a nonfinite result.")
        result.append(derived)
    sheet.from_list(sheet.cols, result, lname=params["label"])
    return sheet_ref(ops, sheet)


def worksheet_result(sheet, labels, rows):
    return {"book_name": sheet.get_book().name, "sheet_name": sheet.name, "columns": labels, "rows": rows}


def worksheet_labels(sheet):
    long_names, short_names = sheet.get_labels("L"), sheet.get_labels("G")
    seen_long = set()
    counts = {}
    labels = []
    for long_name, short_name in zip(long_names, short_names, strict=True):
        if long_name and long_name not in seen_long:
            seen_long.add(long_name)
            name = long_name
        else:
            name = short_name or f"Col{len(labels) + 1}"
        index = counts.get(name, 0)
        counts[name] = index + 1
        labels.append(f"{name}_{index}" if index else name)
    return labels


def put_worksheet_columns(sheet, columns, labels, start=0, trim=True):
    width = len(labels)
    if start + width > 256:
        raise BridgeError("size_limit", "The worksheet write extends beyond 256 columns.")
    if start + width > sheet.cols:
        sheet.cols = start + width
    sheet.clear(start, width)
    for index, (label, values) in enumerate(zip(labels, columns, strict=True), start):
        if values:
            sheet.from_list(index, [float("nan") if value is None else value for value in values])
        sheet.set_label(index, label)
    if trim and width < sheet.cols:
        sheet.cols = width


def write_worksheet(ops, rows, columns=None, book_name=None, sheet_name=None, start_col=0, create=False):
    labels = [f"Col{index + 1}" for index in range(len(rows[0]))] if columns is None else columns
    if len(labels) != len(rows[0]):
        raise BridgeError("invalid_request", "Column labels must match the width of the rows.")
    sheet = ops.csv_target(book_name, sheet_name) if create else ops.find_worksheet(book_name, sheet_name)
    if sheet is None:
        raise BridgeError("worksheet_not_found", "The target worksheet was not found.")
    start = 0 if start_col == "0" else start_col
    if isinstance(start, str):
        start = sheet.lt_col_index(start) - 1
    if not 0 <= start < 256:
        raise BridgeError("column_not_found", "The start column was not found.")
    put_worksheet_columns(sheet, zip(*rows, strict=True), labels, start, trim=start_col in (0, "0"))
    return {"value": {"worksheet": worksheet_result(sheet, labels, sheet.rows)}, "target": sheet_ref(ops, sheet)}


def matches_filter(value, compare, target):
    if value is None or isinstance(value, float) and not math.isfinite(value) or target is None:
        return compare is operator.ne
    try:
        return compare(value, target)
    except TypeError:
        raise BridgeError("invalid_request", "Ordered comparisons require compatible worksheet values.") from None


def filter_worksheet(
    ops, conditions, combine="and", book_name=None, sheet_name=None, output_book=None, output_sheet=None
):
    sheet = ops.find_worksheet(book_name, sheet_name)
    if sheet is None:
        raise BridgeError("worksheet_not_found", "The source worksheet was not found.")
    rows, cols = sheet.rows, sheet.cols
    if not 1 <= cols <= 256 or not 0 <= rows <= 100_000 or rows * cols > 1_000_000:
        raise BridgeError("size_limit", "Worksheet exceeds the synchronous bounds.")
    labels = worksheet_labels(sheet)
    criteria = []
    for entry in conditions:
        column = entry["column"]
        index = column if type(column) is int else labels.index(column) if column in labels else -1
        if not 0 <= index < cols:
            raise BridgeError("column_not_found", "A filter column was not found.")
        criteria.append((index, COMPARE[entry["op"]], entry.get("value")))
    check = all if combine == "and" else any
    selected = [[] for _ in labels]
    if rows:
        columns = sheet.to_list2(0, rows - 1, 0, cols - 1)
        for row in zip(*columns, strict=True):
            if check(matches_filter(row[index], compare, value) for index, compare, value in criteria):
                for column, cell in zip(selected, row, strict=True):
                    column.append(cell)
    dest = ops.csv_target(output_book, output_sheet) if output_book or output_sheet else sheet
    put_worksheet_columns(dest, selected, labels)
    matched = len(selected[0])
    return {
        "value": {
            "worksheet": worksheet_result(dest, labels, matched),
            "matched_rows": matched,
            "total_rows": rows,
        },
        "target": sheet_ref(ops, dest),
    }


def find_matrix(ops, book_name, sheet_name):
    ref = f"[{book_name}]{sheet_name}" if book_name and sheet_name else book_name or sheet_name or ""
    sheet = ops.origin.find_sheet("m", ref)
    if sheet is None and ref:
        for book in ops.origin.pages("m"):
            if (book_name or sheet_name) in (book.name, book.lname):
                sheet = (
                    next((item for item in book if sheet_name in (item.name, item.lname)), None)
                    if book_name and sheet_name
                    else book[0]
                )
                break
    if sheet is None:
        raise BridgeError("matrix_not_found", "The target matrix sheet was not found.")
    return sheet


def matrix_info(sheet):
    depth = sheet.depth
    base = sheet.lt_range(False).rstrip("!")
    return {
        "book_name": sheet.get_book().name,
        "sheet_name": sheet.name,
        "shape": list(sheet.shape),
        "depth": depth,
        "xymap": list(sheet.xymap),
        "labels": sheet.get_labels("L"),
        "data_ranges": [f"{base}!{index + 1}" for index in range(depth)],
    }


def put_matrix(ops, sheet, data, object_index=None, missing_value=None):
    shape = len(data), len(data[0])
    index = 0 if object_index is None else object_index
    if missing_value is not None and object_index is None:
        ops.require_native_origin()
    if object_index is None:
        sheet.depth = 1
        sheet.shape = shape
    elif not 0 <= index < sheet.depth or shape != sheet.shape:
        raise BridgeError(
            "invalid_request", "Single-object writes require an existing index and matching sheet dimensions."
        )
    obj = sheet.obj.MatrixObjects(index)
    if not obj.SetData(data, 0, 0):
        raise BridgeError("matrix_write_failed", "Origin rejected the numeric matrix data.")
    if missing_value is not None and object_index is None:
        set_matrix_missing(ops.origin, sheet, index, missing_value)


def create_matrix(
    ops,
    data=None,
    rows=10,
    cols=10,
    fill_value=0,
    formula=None,
    book_name=None,
    sheet_name=None,
    dstack=False,
    missing_value=None,
    xymap=None,
    labels=None,
):
    if formula is not None or dstack:
        raise BridgeError("invalid_request", "Only bounded numeric matrix creation is supported.")
    if missing_value is not None:
        ops.require_native_origin()
    sheet = ops.origin.new_sheet("m", lname=book_name or "")
    if sheet_name:
        sheet.name = sheet_name
    if data is None:
        data = [[fill_value] * cols for _ in range(rows)]
    put_matrix(ops, sheet, data, missing_value=missing_value)
    if xymap is not None:
        sheet.xymap = tuple(xymap)
    if labels is not None:
        sheet.set_labels(labels, "L")
    return matrix_info(sheet)


def read_matrix(
    ops, book_name=None, sheet_name=None, object_index=0, start_row=0, start_col=0, max_rows=32, max_cols=32
):
    sheet = find_matrix(ops, book_name, sheet_name)
    if not 0 <= object_index < sheet.depth:
        raise BridgeError("invalid_request", "Matrix object index is out of range.")
    rows, cols = sheet.shape
    height = max(0, min(max_rows, rows - start_row))
    width = max(0, min(max_cols, cols - start_col))
    data = matrix_cells(sheet, object_index, start_row, start_col, height, width)
    return {
        "matrix": matrix_info(sheet),
        "object_index": object_index,
        "start_row": start_row,
        "start_col": start_col,
        "returned_shape": [height, width],
        "data": data,
    }


def matrix_cells(sheet, index, row, col, rows, cols):
    if not rows or not cols:
        return [[] for _ in range(rows)]
    values = sheet.obj.MatrixObjects(index).GetData(row, col, row + rows - 1, col + cols - 1)
    return [[value if numeric(value) else None for value in line] for line in values]


def write_matrix(ops, data, book_name=None, sheet_name=None, object_index=None, dstack=False, missing_value=None):
    if dstack:
        raise BridgeError("invalid_request", "Only bounded numeric matrix writes are supported.")
    sheet = find_matrix(ops, book_name, sheet_name)
    put_matrix(ops, sheet, data, object_index, missing_value)
    return matrix_info(sheet)


def transform_matrix(ops, operation, book_name=None, sheet_name=None):
    script = MATRIX_TRANSFORMS.get(operation)
    if script is None:
        raise BridgeError("invalid_request", "Unknown matrix transform.")
    sheet = find_matrix(ops, book_name, sheet_name)
    sheet.activate()
    if sheet.lt_exec(script) is False:
        raise BridgeError("matrix_transform_failed", "Origin rejected the matrix transform.")
    return {"matrix": matrix_info(sheet), "operation": operation}


MATRIX_ACTIONS = {
    "create_matrix": create_matrix,
    "read_matrix": read_matrix,
    "write_matrix": write_matrix,
    "transform_matrix": transform_matrix,
}


def map_panel(ops, panel):
    matrix = panel["series"][0]["kind"].startswith("matrix_")
    sheet = get_sheet(ops, panel["source"], "mat" if matrix else "wks")
    mappings = []
    for spec in panel["series"]:
        cols = {k: column_index(sheet, spec[k]) for k in ("x", "y", "z", "y_error", "response") if k in spec}
        if len(set(cols.values())) != len(cols):
            raise BridgeError("invalid_request", "Series columns must be distinct.")
        if spec["kind"] == "ternary_contour":
            if "response" not in cols or not 3 <= sheet.rows <= 100000:
                raise BridgeError("invalid_request", "Ternary contour needs 3–100000 rows and a response column.")
            values = [sheet.to_list(cols[key]) for key in ("x", "y", "z", "response")]
            if any(len(column) != sheet.rows for column in values):
                raise BridgeError("invalid_request", "Incomplete ternary columns.")
            for idx, row in enumerate(zip(*values)):
                if (
                    not all(numeric(v) for v in row)
                    or min(row[:3]) < 0
                    or not math.isclose(sum(row[:3]), 1, abs_tol=1e-6)
                ):
                    raise BridgeError(
                        "invalid_request",
                        f"Invalid ternary data at row {idx}.",
                        "use three fractions summing to one and a finite response",
                    )
        mappings.append((spec, cols))
    return sheet, mappings


def special_graph(ops, sheet, kind, cols, projected=False):
    if kind == "hexbin":
        sheet.activate()
        x, y = cols["x"], cols["y"]
        existing = {graph.name for graph in ops.origin.graph_list("p")}
        ops.origin.lt_exec(
            f"plot_heatmapxy iy:={sheet.lt_range(False)}!({x + 1},{y + 1}) shape:=hex template:=Hexbin;"
        )
        graphs = [graph for graph in ops.origin.graph_list("p") if graph.name not in existing]
        if len(graphs) != 1:
            raise BridgeError("plot_failed", "Origin did not create one Hexbin graph.")
        graph = graphs[0]
        return graph, 136
    template, plot_type = SPECIAL[kind]
    if not kind.startswith("matrix_"):
        existing = {graph.name for graph in ops.origin.graph_list("p")}
        if "z" in cols:
            if sheet.rows > 100000:
                raise BridgeError("size_limit", "XYZ input exceeds 100000 rows.")
            sheet.activate()
            # Native ternary contour infers the third fraction from X,Y.
            zkey = "response" if kind == "ternary_contour" else "z"
            indexes = ",".join(str(cols[k] + 1) for k in ("x", "y", zkey))
            command = f"plotxyz iz:={sheet.lt_range(False)}!({indexes})"
        else:
            sheet.activate()
            command = f"plotxy iy:={sheet.lt_range(False)}!({cols['x']+1},{cols['y']+1})"
        ok = ops.origin.lt_exec(f"{command} plot:={plot_type} ogl:=<new template:={template}>;")
        graphs = [graph for graph in ops.origin.graph_list("p") if graph.name not in existing]
        if len(graphs) != 1:
            raise BridgeError("plot_failed", f"Expected one {kind} graph: {ok}, {len(graphs)}.")
        return graphs[0], {"polar": 200, "ternary": 201}.get(kind, plot_type)
    graph = ops.origin.new_graph(template="glCMAPProject" if projected else template)
    graph[0].add_mplot(sheet, 0, type=plot_type)
    graph[0].rescale()
    return graph, plot_type


def configure_axes(layer, panel, right):
    result = {}
    for key in ("y2",) if right else ("x", "y"):
        config = (panel.get("axes") or {}).get(key, {})
        axis = layer.axis(key[0])
        if "scale" in config:
            axis.scale = config["scale"]
        if "limits" in config:
            axis.limits = tuple(config["limits"])
        if "title" in config:
            obj = layer.label({"x": "XB", "y": "YL", "y2": "YR"}[key])
            if obj is None:
                raise BridgeError("axis_failed", "Missing axis title object.")
            obj.text = config["title"]
        result[key] = {"limits": axis.limits[:2], "scale": axis.scale, "title": layer.axis(key).title}
    return result


def paint(plot, spec):
    if spec.get("color"):
        plot.color = spec["color"]
    if spec.get("opacity") is not None:
        plot.transparency = round(100 * (1 - spec["opacity"]))


def read_paint(plot, spec, actual):
    if spec.get("color"):
        actual["color"] = "#%02X%02X%02X" % tuple(plot.color)
        if actual["color"] != spec["color"].upper():
            raise BridgeError("graph_style_failed", "Origin did not retain the series color.")
    if spec.get("opacity") is not None:
        actual["opacity"] = 1 - plot.transparency / 100
        if abs(actual["opacity"] - spec["opacity"]) > 0.00501:
            raise BridgeError("graph_style_failed", "Origin did not retain the requested opacity.")


def layer_box(layer):
    return [layer.get_float(k) for k in ("left", "top", "width", "height")]


def place_layer(graph, index, panel, layout):
    layer = graph[index]
    box = layer_box(layer)
    inset = panel.get("inset")
    if inset:
        px, py, pw, ph = layer_box(graph[inset["parent"]])
        x, y, w, h = inset["box"]
        box = [px + pw * x, py + ph * y, pw * w, ph * h]
    elif layout.get("shared_x"):
        box = [15, 8, 77, 54] if not index else [15, 65, 77, 16]
    elif layout["cols"] == 2:
        box = (
            [11 + 48 * (index % 2), 12, 36, 68]
            if layout["rows"] == 1
            else [11 + 48 * (index % 2), 7 + 47 * (index // 2), 36, 33]
        )
    if layout["cols"]==2 and not inset and panel["series"][0]["kind"].startswith("matrix_"):
        box[2] -= 9
    if panel.get("equal_aspect"):
        xa, ya = (panel["axes"][k]["limits"] for k in ("x", "y"))
        ratio = abs((xa[1] - xa[0]) / (ya[1] - ya[0])) * graph.get_float("height") / graph.get_float("width")
        w, h = min(box[2], box[3] * ratio), min(box[3], box[2] / ratio)
        if min(w, h) < 3:
            raise BridgeError(
                "layout_failed", "Equal units would collapse the graph.", "reduce the ratio of X and Y spans"
            )
        box = [box[0] + (box[2] - w) / 2, box[1] + (box[3] - h) / 2, w, h]
    for key, v in zip(("left", "top", "width", "height"), box):
        layer.set_float(key, v)
    if panel.get("open_frame"):
        layer.activate()
        layer.set_int("showframe", 0)
        for axis in ("x", "y"):
            layer.set_int(axis + ".showaxes", 1)
            layer.set_int(axis + ".ticks", 2)
            layer.set_int(axis + ".opposite", 0)
            layer.set_int(axis + ".showopposite", 0)
    if inset:
        for k in ("XB", "YL"):
            if (title := layer.label(k)) is not None:
                title.show = False
        layer.lt_exec("layer.x.ticklabel.pt=6;layer.y.ticklabel.pt=6;")
    if layout.get("shared_x") and index == 0:
        layer.label("XB").show = False
        layer.lt_exec("layer.x.showlabels=0;")
    if layout.get("shared_x") and index == 1:
        layer.lt_exec("layer.link=1;layer.x.link=1;")


def coordinate(axis, fraction):
    a, b = axis.limits[:2]
    return a * (b / a) ** fraction if axis.scale == 2 else a + (b - a) * fraction


def relative(axis, value):
    a, b = axis.limits[:2]
    if axis.scale == 2:
        if value <= 0:
            raise BridgeError("label_failed", "Log axis labels must have positive coordinates.")
        return math.log(value / a) / math.log(b / a)
    return (value - a) / (b - a)


def place_text(layer, panel, formats, index, dual, labels, issues):
    legend = layer.label("Legend")
    xa, ya = layer.axis("x"), layer.axis("y")
    _, _, width, height = layer_box(layer)
    occupied = list(panel.get("_reserved", []))
    samples = panel.get("_sample", [])

    def cost(x, y, w, h):
        return sum(x <= a <= x + w and y <= b <= y + h for a, b in samples)

    show = panel.get("legend")
    if show is None and any(s.get("name") for j, _, s in formats if dual or j == index):
        show = True
    if dual and index:
        if legend is not None:
            legend.show = False
        return
    if show and legend is None:
        layer.lt_exec("legend -r;")
        legend = layer.label("Legend")
    if legend is not None and show is not None:
        legend.show = show
        if show:
            named = any(s.get("name") for j, _, s in formats if dual or j == index)
            entries = []
            for j, pos, spec in formats:
                if not dual and j != index:
                    continue
                name = spec.get("name")
                if named and not name or not named and spec["kind"] == "band":
                    continue
                key = f"{j+1}.{pos+1}" if dual else str(pos + 1)
                entries.append(r"\l(" + key + ") " + (name or f"%({key})"))
            if entries:
                legend.text = "\n".join(entries)
            size = panel.get("legend_size_pt") or 9
            legend.set_float("fsize", size)
            pos = panel.get("legend_position")
            w = min(
                0.95,
                (max((len(s.get("name", "")) for j, _, s in formats if dual or j == index), default=0) + 6)
                * 0.65
                * size
                / 9
                / width,
            )
            h = min(0.95, (len(entries) + 0.5) * 3.6 * size / 9 / height)
            corners = [
                (0.03 if p[1] == "w" else 0.97 - w, 0.03 if p[0] == "n" else 0.97 - h)
                for p in ([pos] if pos else ["ne", "nw", "se", "sw"])
            ]

            def penalty(point):
                x, y = point
                return cost(x, y, w, h) + 10000 * sum(
                    x < a + c and x + w > a and y < b + d and y + h > b for a, b, c, d in occupied
                )

            x, y = min(corners, key=penalty)
            if penalty((x, y)) > 0:
                issues.append("legend_overlap_risk")
            legend.set_float("x1", coordinate(xa, x))
            legend.set_float("y1", coordinate(ya, 1 - y))
            occupied.append((x, y, w, h))
    for v in panel.get("vertical_lines") or []:
        line = layer.add_line(v, ya.limits[0], v, ya.limits[1])
        line.color = "#888888"
        line.width = 0.8
        line.set_int("style", 2)
    for note in panel.get("labels") or []:
        x, y = relative(xa, note["x"]), 1 - relative(ya, note["y"])
        text = note["text"]
        size = 7 if panel.get("inset") else 10
        w, h = min(0.96, (len(text) + 1) * 0.65 * size / 10 / width), min(0.96, 3.8 * size / 10 / height)
        left = min(max(0.02, x), 0.98 - w)
        top = min(max(0.02, y), 0.98 - h)
        choices = []
        for delta in (0, -1, 1, -2, 2, -3, 3):
            t = top + delta * h
            if (
                t >= 0.01
                and t + h <= 0.99
                and not any(left < a + c and left + w > a and t < b + d and t + h > b for a, b, c, d in occupied)
            ):
                choices.append((cost(left, t, w, h), abs(delta), t))
        if choices:
            hits, _, top = min(choices)
            if hits:
                issues.append("label_curve_overlap_risk: " + text)
        else:
            issues.append("label_overlap: " + text)
        label = layer.add_label(text, coordinate(xa, left), coordinate(ya, 1 - top))
        if label is None:
            raise BridgeError("label_failed", "Origin could not add a label.")
        label.set_float("fsize", size)
        if len(text) == 1 and text.islower():
            label.set_int("bold", 1)
        occupied.append((left, top, w, h))
        labels.append(label.text)


def sample_curves(layer, sheet, columns):
    # Bound the work for dense point clouds. This is a placement heuristic.
    if sheet.rows > 20000:
        return []
    xa, ya = layer.axis("x"), layer.axis("y")
    xscale, yscale = xa.scale, ya.scale

    def transform(axis, scale):
        a, b = axis.limits[:2]
        if scale == 2:
            return lambda v: math.log(v / a) / math.log(b / a)
        return lambda v: (v - a) / (b - a)

    fx, fy = transform(xa, xscale), transform(ya, yscale)
    result = []
    for spec, cols in columns:
        if spec["kind"] == "band" or spec.get("axis") == "y2":
            continue
        stride = max(1, sheet.rows // 96)
        for x, y in zip(sheet.to_list(cols["x"])[::stride], sheet.to_list(cols["y"])[::stride]):
            if numeric(x) and numeric(y) and (xscale != 2 or x > 0) and (yscale != 2 or y > 0):
                result.append((fx(x), 1 - fy(y)))
    return result


def page_state(graph, dual=False):
    axes, boxes, legends = [], [], []
    for i, layer in enumerate(graph):
        boxes.append(layer_box(layer))
        axes.append(configure_axes(layer, {}, dual and i == 1))
        obj = layer.label("Legend")
        legends.append({"visible": bool(obj.show), "text": obj.text[:1024]} if obj is not None else None)
    labels = []
    for layer in graph:
        for obj in layer.obj.GraphObjects:
            if obj.Name.startswith("Text") and len(labels) < 64:
                label = layer.label(obj.Name)
                if label is not None:
                    labels.append(label.text[:100])
    return {
        "axes": axes,
        "boxes": boxes,
        "legends": legends,
        "labels": labels,
        "page_size": [graph.get_float("width"), graph.get_float("height")],
        "axis_visibility": [[l.get_int("x.showaxes"), l.get_int("y.showaxes")] for l in graph],
    }


COLOR_MAPS = {
    "viridis": "Viridis.pal",
    "inferno": "Inferno.pal",
    "magma": "Magma.pal",
    "gray": "GrayScale.pal",
    "blue_white": "Lite Blue.pal",
    "diverging": "RedWhiteBlue.pal",
}


def color_scale(graph, panel, spec, sheet, cols, metrics, publication, index=0):
    plot = graph[index].plot_list()[0]
    kind = spec["kind"]
    name = panel.get("colormap")
    if not name and publication:
        name = "viridis"
    if kind == "hexbin" and publication and not panel.get("levels"):
        high = max(1, max(plot.zlevels["levels"]))
        plot.zlevels = {"levels": [0.5] + [float(2**i) for i in range(math.ceil(math.log2(high)) + 1)], "minors": 2}
    if kind == "matrix_heatmap":
        graph[index].lt_exec("layer.cmap.ColorMiss=LT_to_oc(color(white));")
    if panel.get("scale_title"):
        title = graph[index].label("ZCOLORS")
        if title is not None:
            title.text = panel["scale_title"]
        if "visible_scale" not in metrics:
            graph[index].lt_exec("spectrum1.title.show=0;")
        graph[index].add_label(
            panel["scale_title"], coordinate(graph[index].axis("x"), 1.04), coordinate(graph[index].axis("y"), 1.05)
        ).set_float("fsize", 9)
    if panel.get("levels"):
        plot.zlevels = {"levels": panel["levels"], "minors": 3}
    if name:
        plot.colormap = COLOR_MAPS[name]
        if name == "viridis":
            graph[index].lt_exec("layer.cmap.flippal=1;")
        if plot.colormap.lower() != COLOR_MAPS[name].lower():
            raise BridgeError("graph_style_failed", "Origin did not retain the requested color map.")
    metrics["color_scale"] = {"palette": plot.colormap, "levels": plot.zlevels["levels"]}
    if kind == "ternary_contour":
        values = sheet.to_list(cols["response"])
        limits = metrics["color_scale"]["levels"]
        if not panel.get("levels") and (min(limits) > min(values) + 1e-6 or max(limits) < max(values) - 1e-6):
            raise BridgeError(
                "plot_failed", "Ternary color scale does not cover the response.", "verify the response column"
            )
        metrics["ternary"] = {"columns": cols, "range": [min(values), max(values)], "rows": len(values)}


def check_binding(metric, sheet, cols=None):
    source = metric.get("source_range")
    metric["binding"] = "unknown"
    if not source or "!" not in source:
        return
    address, names = source.split("!", 1)
    if address.casefold() not in (sheet.lt_range().casefold(), sheet.lt_range(False).casefold()):
        raise BridgeError("binding_mismatch", "Plot references a different sheet.")
    metric["binding"] = "sheet"
    if cols:
        names = re.sub(r'"[^"]*"', "", names).strip("()").split(",")
        if metric.get("coordinate_type") == 2 and names[:1] == [""] and len(names) == 3:
            # Origin stores A,B and infers C for simplex line and point plots.
            names, cols = names[1:], cols[:2]
        if len(names) == len(cols) and all(re.fullmatch("[A-Z]+", n) for n in names):

            def letter(i):
                return (letter(i // 26 - 1) if i >= 26 else "") + chr(65 + i % 26)

            if names != [letter(i) for i in cols]:
                raise BridgeError("binding_mismatch", "Plot uses different source columns.")
            metric["binding"] = "columns"


def bind_tracks(ops, panel):
    records = []
    for spec in panel.get("tracks") or []:
        w = get_sheet(ops, spec["source"], "wks")
        idx = spec["columns"]
        if not 1 <= w.rows <= 100000 or min(idx) < 0 or max(idx) >= w.cols:
            raise BridgeError("invalid_request", "Invalid track range.")
        values = [w.to_list(i) for i in idx]
        if not all(len(v) == w.rows and all(numeric(f) for f in v) for v in values):
            raise BridgeError("invalid_request", "Tracks require complete numeric columns.")
        if spec["kind"] == "star" and w.rows != 1:
            raise BridgeError("invalid_request", "A callout needs one location.")
        if panel["series"][0]["kind"] == "ternary_contour":
            if any(min(row) < -1e-10 or abs(sum(row) - 1) > 1e-6 for row in zip(*values)):
                raise BridgeError("invalid_request", "Invalid composition overlay.")
        records.append((w, spec, values))
    return records


def set_box(layer, box):
    for key, v in zip(("left", "top", "width", "height"), box):
        layer.set_float(key, v)


def edge_tracks(op, graph, panel, tracks):
    main = graph[0]
    x, y = [panel["axes"][a]["limits"] for a in ("x", "y")]
    width, height = 52, 56
    if panel.get("equal_aspect"):
        ratio = abs((x[1] - x[0]) / (y[1] - y[0])) * graph.get_float("height") / graph.get_float("width")
        width, height = min(width, height * ratio), min(height, width / ratio)
    left = 11 + (52 - width) / 2
    top = 54 - height / 2
    set_box(main, [left, top, width, height])
    for w, spec, values in tracks:
        upper = spec["position"] == "top"
        layer = graph.add_layer(0)
        a, b = spec["columns"]
        plot = layer.add_plot(w, colx=a, coly=b, type=200)
        plot.color = spec["color"]
        layer.set_float("plot1.line.width", 1.4)
        if spec["kind"] == "area":
            plot.set_fill_area(op.ocolor(spec["color"]), 7)
            plot.transparency = 30
        low, high = min(values[1 if upper else 0]), max(values[1 if upper else 0])
        low = min(0, low)
        freq = (low, high + max(1e-9, high - low) * 0.08)
        layer.set_xlim(*(x if upper else freq))
        layer.set_ylim(*(freq if upper else y))
        if upper:
            set_box(layer, [left, top - 18, width, 17])
        else:
            set_box(layer, [left + width + 1, top, 12, height])
        layer.lt_exec(
            "layer.showframe=0;layer.x.showaxes=0;layer.y.showaxes=0;layer.x.showlabels=0;layer.y.showlabels=0;"
        )
        for k in ("XB", "YL", "Legend"):
            obj = layer.label(k)
            if obj is not None:
                obj.show = False
    main.activate()
    main.lt_exec("doc -uw;")
    dx = graph.get_float("width") * 0.155
    for obj in main.obj.GraphObjects:
        label = main.label(obj.Name)
        if obj.Name.upper() == "SPECTRUM1" or (
            obj.Name.startswith("Text") and label.text == panel.get("scale_title")
        ):
            label.set_float("left", label.get_float("left") + dx)
            if obj.Name.startswith("Text"):
                label.set_float("fsize", 12)
                label.set_float("top", label.get_float("top") - 75)
    for layer in list(graph)[1:]:
        layer.activate()
        layer.lt_exec("legend -r;doc -uw;")
        legend = layer.label("Legend")
        if legend is not None:
            legend.show = False
    main.activate()


def ternary_tracks(op, graph, tracks):
    layer = graph[0]
    callout = None
    for w, spec, values in tracks:
        a, b, c = spec["columns"]
        mode = spec["kind"]
        points = mode in ("points", "star")
        plot = layer.add_plot(w, colx=a, coly=b, type=201 if points else 200)
        plot.color = spec["color"]
        if points:
            plot.symbol_kind = 2 if mode == "points" else 18
            plot.symbol_size = 8 if mode == "points" else 13
            plot.symbol_interior = 3 if mode == "points" else 0
            plot.set_cmd("-w 700")
        if mode == "dashed":
            plot.set_cmd("-d 1", "-w 700")
        if mode == "area":
            plot.set_fill_area(op.ocolor(spec["color"]), 7)
            plot.transparency = 32
        if mode == "star" and spec.get("name"):
            x, y = values[0][0], values[1][0]
            # Project the anchor into an empty part of the simplex.
            tx = max(0.02, min(0.6, x - 0.10))
            ty = min(0.84 - tx, y + 0.29)
            if ty - y < 0.1:
                ty = max(0.05, y - 0.23)
            leader = layer.add_line(x, y, tx, ty)
            leader.color = "#FFFFFF"
            text = layer.add_label(spec["name"], tx, ty)
            text.color = "#FFFFFF"
            text.set_float("fsize", 12)
            callout = text.text
    return callout


def surface_tracks(ops, graph, matrix, tracks):
    layer = graph[0]
    nr, nc = matrix.shape
    z = matrix.obj.MatrixObjects(0).GetData(0, 0, nr - 1, nc - 1)
    lo, hi = min(map(min, z)), max(map(max, z))
    span = hi - lo
    if not all(numeric(v) for row in z for v in row) or span <= 0:
        raise BridgeError("invalid_request", "Surface requires a nonconstant matrix.")
    floor = lo - 0.55 * span
    plane = ops.origin.new_sheet("m", lname="XY projection")
    plane.depth = 2
    plane.shape = (nr, nc)
    for i, data in enumerate(([[floor] * nc for _ in range(nr)], z)):
        if not plane.obj.MatrixObjects(i).SetData(data, 0, 0):
            raise BridgeError("plot_failed", "Cannot bind the floor matrix.")
    plane.xymap = matrix.xymap
    graph.activate()
    layer.add_mplot(plane, 0, cm=1, type=103)
    for index, plot in enumerate(layer.plot_list()):
        plot.colormap = "Viridis.pal"
        layer.set_int(f"plot{index+1}.cmap.flippal", 1)

    def format_plot(i, mode, color=0):
        graph.activate()
        layer.activate()
        ops.origin.lt_exec(f"int mcpTrackStatus=origin_mcp_format_track({i},{mode},{int(color)});")
        if ops.origin.lt_int("mcpTrackStatus") != 1:
            raise BridgeError("graph_style_failed", "Track theme unavailable.")

    labels = []
    endpoints = []
    for w, spec, values in tracks:
        x, y, zcol = spec["columns"]
        line = ops.origin.new_sheet("w", lname="Projected path")
        for i, vs in enumerate([values[0], values[1], [floor + 0.004 * span] * w.rows]):
            line.from_list(i, vs)
        graph.activate()
        for src, idx in ((w, (x, y, zcol)), (line, (0, 1, 2))):
            plot = layer.add_plot(src, colx=idx[0], coly=idx[1], colz=idx[2], type=240)
            n = len(layer.plot_list())
            plot.color = spec["color"]
            format_plot(n - 1, 2, ops.origin.ocolor(spec["color"]))
            endpoints.append((src, idx, spec["color"]))
        labels.append(r"\l(" + str(n - 1) + ") " + spec["name"])
    markers = ops.origin.new_sheet("w", lname="Path endpoints")
    for src, idx, color in endpoints:
        for j in (0, -1):
            start = (len(layer.plot_list()) - 2 - 2 * len(tracks)) * 3
            for i, col in enumerate(idx):
                markers.from_list(start + i, [src.to_list(col)[j]])
            graph.activate()
            dot = layer.add_plot(markers, colx=start, coly=start + 1, colz=start + 2, type=240)
            dot.color = color
            format_plot(len(layer.plot_list()) - 1, 3 if j == 0 else 4, ops.origin.ocolor(color))
            # Origin C internal symbol IDs differ from the public LabTalk IDs.
            dot.symbol_kind = 2 if j == 0 else 18
            dot.symbol_interior = 3 if j == 0 else 1
            dot.symbol_size = 11 if j == 0 else 16
    layer.rescale()
    format_plot(0, 0)
    format_plot(1, 1)
    layer.set_float("z.from", floor)
    layer.lt_exec(
        "layer.x.ticklabel.pt=10;layer.y.ticklabel.pt=10;layer.z.ticklabel.pt=10;layer.x.label.pt=12;layer.y.label.pt=12;"
    )
    layer.lt_exec("spectrum1.title.show=0;legend -r;layer -cam -A 150 -I 32 -R 0;")
    set_box(layer, [11, 13, 66, 76])
    scale = layer.label("SPECTRUM1")
    if scale is not None:
        scale.set_float("left", scale.get_float("left") + graph.get_float("width") * 0.035)
    for key, title in (("XB", "X"), ("YL", "Y"), ("ZF", "Loss"), ("ZCOLORS", "Loss")):
        label = layer.label(key)
        if label is not None:
            label.text = title
    legend = layer.label("Legend")
    if legend is not None:
        legend.text = "\n".join(labels)
        legend.set_float("left", 120)
        legend.set_float("top", 100)
        legend.show = True
    return floor


def draw(ops, params):
    ops.require_native_origin()
    panels, style = params["panels"], params.get("style")
    tracks = bind_tracks(ops, panels[0])
    mapped = [map_panel(ops, p) for p in panels]
    sheet, series = mapped[0]
    first, cols = series[0]
    kind = first["kind"]
    if len(mapped) == 1 and (kind in SPECIAL or kind == "hexbin"):
        graph, expected = special_graph(ops, sheet, kind, cols, bool(tracks) and kind == "matrix_surface")
        metrics = apply_style(ops.origin, graph, style) if style else graph_metrics(ops.origin, graph)
        # Origin reports polar lines and ternary points as ordinary plots in special coordinates.
        coordinate = {"polar": 1, "ternary": 2, "ternary_contour": 2}.get(kind, 0)
        actual = [(p["plot_type"], p["coordinate_type"]) for layer in metrics["layers"] for p in layer]
        if actual != [(expected, coordinate)]:
            raise BridgeError("plot_failed", f"Unexpected {kind} native type: {metrics['layers']}")
        if kind != "hexbin":
            check_binding(metrics["layers"][0][0], sheet)
        if kind in {"ternary", "ternary_contour"}:
            layer = graph[0]
            titles = {}
            for key, roles in (("x", ("XB", "XT")), ("y", ("YR", "YL")), ("z", ("ZF", "ZB"))):
                for role in roles:
                    obj = layer.label(role)
                    if obj is not None and obj.show:
                        value = sheet.get_labels()[cols[key]]
                        if value and len(value) <= 80 and not any(c in value for c in "\\%$;\r\n"):
                            obj.text = value
                        titles[key] = [role, obj.text]
                        break
            metrics["axis_objects"] = titles
            if len(titles) != 3:
                metrics["layout_warnings"] = ["unresolved_ternary_title"]
        if kind in {"hexbin", "matrix_heatmap", "matrix_contour"}:
            p = panels[0]
            layer = graph[0]
            configure_axes(layer, p, False)
            if p.get("equal_aspect"):
                place_layer(graph, 0, p, params["layout"])
            if p.get("identity_line"):
                x, y = (sorted(layer.axis(k).limits[:2]) for k in ("x", "y"))
                lo, hi = max(x[0], y[0]), min(x[1], y[1])
                if lo >= hi:
                    raise BridgeError("invalid_request", "No overlap for the identity line.")
                guide = layer.add_line(lo, lo, hi, hi)
                guide.color = "#888888"
                guide.set_int("style", 2)
            if p.get("labels"):
                place_text(layer, p, [], 0, False, [], metrics.setdefault("layout_warnings", []))
            metrics.update(page_state(graph))
        if kind in {"hexbin", "ternary_contour", "contour", "matrix_heatmap", "matrix_contour"}:
            color_scale(graph, panels[0], first, sheet, cols, metrics, bool(style))
        if kind.startswith("matrix_"):
            metrics["matrix"] = {"shape": sheet.shape, "xymap": sheet.xymap}
        if tracks:
            metrics["graph_name"] = graph.name
            if kind == "ternary_contour":
                metrics["callout"] = ternary_tracks(ops.origin, graph, tracks)
            elif kind == "matrix_surface":
                metrics["floor"] = surface_tracks(ops, graph, sheet, tracks)
            else:
                edge_tracks(ops.origin, graph, panels[0], tracks)
                metrics.update(page_state(graph))
            graph.activate()
            ops.origin.lt_exec("doc -uw;")
            metrics.update(graph_metrics(ops.origin, graph))
            if kind == "matrix_surface":
                native = metrics["layers"][0]
                n = len(tracks)
                if (
                    len(native) != 2 + 6 * n
                    or native[1].get("flat") != 1
                    or native[1].get("offset") != 0
                    or any(p.get("connect") != 1 or p.get("drop_z") != 0 for p in native[2 : 2 + 2 * n])
                    or [p.get("symbol_kind") for p in native[2 + 2 * n :]] != [2, 18] * (2 * n)
                ):
                    raise BridgeError("plot_failed", "Origin did not retain the projected path styles.")
            metrics["tracks"] = []
            for i, (w, spec, values) in enumerate(tracks):
                layer, index = (
                    (i + 1, 0) if spec["position"] else (0, 2 + 2 * i if kind == "matrix_surface" else 1 + i)
                )
                if layer >= len(metrics["layers"]) or index >= len(metrics["layers"][layer]):
                    raise BridgeError("plot_failed", "Missing bound curve.")
                curve = metrics["layers"][layer][index]
                check_binding(curve, w, spec["columns"])
                if curve["binding"] != "columns":
                    raise BridgeError("binding_mismatch", "Cannot verify the track columns.")
                metrics["tracks"].append(
                    dict(
                        layer=layer,
                        index=index,
                        rows=w.rows,
                        position=spec["position"],
                        kind=spec["kind"],
                        source=w.lt_range(),
                    )
                )
        graph.activate()
        ops.origin.lt_exec("doc -uw;")
        return {"ref": graph_ref(ops, graph), "plot_metrics": metrics}

    dual = any(s.get("axis") == "y2" for s, _ in series)
    graph = ops.origin.new_graph(lname="Workflow Figure", template="doubleY" if dual else "Line")
    formats = []
    matrices = {}
    for i, (sheet, series) in enumerate(mapped):
        if i:
            graph.add_layer()
        for spec, cols in series:
            index = 1 if spec.get("axis") == "y2" else i
            layer = graph[index]
            before = len(layer.plot_list())
            kind = spec["kind"]
            if kind.startswith("matrix_"):
                layer.add_mplot(sheet, 0, type=SPECIAL[kind][1])
                matrices[i] = (sheet, spec, cols)
                continue
            layer.add_plot(
                sheet, colx=cols["x"], coly=cols["y"], colyerr=cols.get("y_error", -1), type=PLOT_TYPES[kind]
            )
            if kind == "band":
                layer.add_plot(sheet, colx=cols["x"], coly=cols["z"], type=200)
            count = 2 if kind in ("band", "errorbar") else 1
            if len(layer.plot_list()) != before + count:
                raise BridgeError("plot_failed", "Origin did not create all requested series.")
            formats.append((index, before, spec))
    for layer in graph:
        layer.rescale()
    layout = params["layout"]
    if layout["rows"] == 2 and layout["cols"] == 1 and not layout.get("shared_x"):
        graph.activate()
        if not ops.origin.lt_exec(f"layarrange row:={layout['rows']} col:={layout['cols']};"):
            raise BridgeError("layout_failed", "Origin could not arrange the figure layers.")
    if style:
        apply_style(ops.origin, graph, style)
    for index, pos, spec in formats:
        layer = graph[index]
        plots = layer.plot_list()
        plot = plots[pos]
        if spec["kind"] == "band":
            layer.activate()
            color = ops.origin.ocolor(spec.get("color", "#8491B4"))
            plot.set_fill_area(color, 9, color)
        if spec.get("dashed"):
            plot.set_cmd("-d 1")
        for item in plots[pos : pos + (2 if spec["kind"] == "band" else 1)]:
            paint(item, spec)
            if "symbol_size_pt" in spec:
                item.symbol_size = spec["symbol_size_pt"]
    labels, issues = [], []
    for p in panels:
        if p.get("inset"):
            panels[p["inset"]["parent"]].setdefault("_reserved", []).append(p["inset"]["box"])
    for index, layer in enumerate(graph):
        panel = panels[0 if dual else index]
        configure_axes(layer, panel, dual and index == 1)
        if dual:
            primary = next((spec.get("color") for i, _, spec in formats if i == index), None)
            if primary:
                layer.label("YR" if index else "YL").color = primary
                color = ops.origin.ocolor(primary)
                layer.lt_exec(f"layer.y.color={color};layer.y.ticklabel.color={color};")
        if not dual:
            place_layer(graph, index, panel, layout)
        if (panel.get("labels") or panel.get("legend")) and not (dual and index):
            panel["_sample"] = sample_curves(layer, *mapped[index])
        place_text(layer, panel, formats, index, dual, labels, issues)
    scales = {}
    for index, (sheet, spec, cols) in matrices.items():
        layer = graph[index]
        layer.activate()
        # Rebuilding a missing spectrum on a Line layer crashes Origin 10.4.0.131.
        # Leave the native scale object alone and return levels in metrics.
        scales[str(index)] = {"visible_scale": "unverified"}
        color_scale(graph, panels[index], spec, sheet, cols, scales[str(index)], bool(style), index)
    metrics = graph_metrics(ops.origin, graph)
    if len(metrics["layers"]) != (2 if dual else len(panels)):
        raise BridgeError("plot_failed", "Unexpected number of graph layers.")
    if matrices:
        metrics["scales"] = scales
        for index, (sheet, spec, cols) in matrices.items():
            plots = metrics["layers"][index]
            if len(plots)!=1 or plots[0]["plot_type"] != SPECIAL[spec["kind"]][1]:
                raise BridgeError("plot_failed","Missing or incompatible matrix layer.")
            check_binding(plots[0], sheet)
    metrics["graph_name"]=graph.name
    metrics["panel_layers"] = [[0,1]] if dual else [[i] for i in range(len(panels))]
    metrics.update(
        page_state(graph, dual),
        labels=labels,
        layout_warnings=issues,
        page_size=[graph.get_float("width"), graph.get_float("height")],
    )
    for i, panel in enumerate(panels):
        if panel.get("equal_aspect"):
            _, _, w, h = metrics["boxes"][i]
            a = metrics["axes"][i]
            dx, dy = (abs(a[k]["limits"][1] - a[k]["limits"][0]) for k in ("x", "y"))
            pw, ph = metrics["page_size"]
            if not math.isclose(w * pw / dx, h * ph / dy, rel_tol=0.01):
                raise BridgeError("layout_failed", "Origin did not retain equal units.")
    for index, pos, spec in formats:
        sheet, mappings = mapped[0 if dual else index]
        cols = next(c for s, c in mappings if s is spec)
        if len(metrics["layers"][index]) < pos + (2 if spec["kind"] in ("band","errorbar") else 1):
            raise BridgeError("plot_failed","Missing requested plot.")
        check_binding(metrics["layers"][index][pos], sheet, [cols["x"],cols["y"]])
        if spec["kind"] == "band":
            check_binding(metrics["layers"][index][pos+1], sheet, [cols["x"],cols["z"]])
        plot = graph[index].plot_list()[pos]
        actual = metrics["layers"][index][pos]
        read_paint(plot, spec, actual)
        if spec["kind"] == "band":
            read_paint(graph[index].plot_list()[pos + 1], spec, metrics["layers"][index][pos + 1])
    return {"ref": graph_ref(ops, graph), "plot_metrics": metrics}


def graph_ref(ops, graph):
    return {"kind": "graph", "graph": graph.name, "project": ops.project_id}


def slice_sheet(ops, params):
    source = params["source"]
    sheet = get_sheet(ops, source, source["kind"])
    row, col = params["row"], params["col"]
    rows, cols = params["rows"], params["cols"]
    if not 1 <= rows <= 12 or not 1 <= cols <= 8 or row < 0 or col < 0:
        raise BridgeError("size_limit", "A slice may contain at most 12 rows and 8 columns.")
    height, width = sheet.shape
    if source["kind"] == "wks":
        height = sheet.rows
    if row >= height or col >= width:
        return {"cells": []}
    end_row, end_col = min(row + rows, height), min(col + cols, width)
    if source["kind"] == "wks":
        columns = sheet.to_list2(row, end_row - 1, col, end_col - 1)
        values = zip(*columns, strict=True)
    else:
        values = matrix_cells(sheet, 0, row, col, end_row - row, end_col - col)
    cells = []
    for line in values:
        cells.append(
            [v if numeric(v) or type(v) is bool else v[:120] if isinstance(v, str) else None for v in line]
        )
    return {"cells": cells}


def invoke(ops, params):
    op = params["op"]
    ops.sync_project()
    if op == "file":
        ref = {"kind": "file", "path": params["path"]}
    elif op == "import":
        ready_source(ops, params["source"], "file")
        prepared = params.get("prepared_csv")
        if not isinstance(prepared, dict) or set(prepared) != {"path", "rows", "cols", "last_nonempty_row"}:
            raise BridgeError("invalid_request", "The Daemon must prepare the CSV before Origin can import it.")
        sheet = ops.import_prepared_csv(**prepared)
        ref = sheet_ref(ops, sheet)
    elif op == "filter":
        ref = filter_rows(ops, params)
    elif op == "derive":
        ref = derive_column(ops, params)
    elif op == "matrix":
        cols, rows = params["cols"], params["rows"]
        if (
            type(rows) is not int
            or type(cols) is not int
            or not 1 <= rows * cols <= 40000
            or not 1 <= min(rows, cols) <= max(rows, cols) <= 256
        ):
            raise BridgeError("size_limit", "Invalid bounded matrix shape.")
        data = params.get("data")
        if data is not None:
            if (
                not isinstance(data, list)
                or len(data) != rows
                or any(
                    not isinstance(row, list)
                    or len(row) != cols
                    or not all(
                        (params.get("allow_missing") and value is None) or (numeric(value) and abs(value) <= 1e100)
                        for value in row
                    )
                    for row in data
                )
            ):
                raise BridgeError("invalid_request", "Matrix JSON requires a rectangular array of finite numbers.")
            ops.require_native_origin()
        matrix = ops.origin.new_sheet("m", lname="Workflow Matrix")
        matrix.shape = rows, cols
        ref = sheet_ref(ops, matrix, "mat")
        if data is not None:
            write_matrix_json(ops.origin, matrix, data)
        if params.get("xymap"):
            matrix.xymap = tuple(params["xymap"])
    elif op == "figure":
        return draw(ops, params)
    elif op == "style_graph":
        source = ready_source(ops, params["source"], "graph")
        graph = ops.origin.find_graph(source["graph"])
        if graph is None:
            raise BridgeError(
                "object_not_found", "The referenced graph is unavailable.", "inspect the current project"
            )
        ops.require_native_origin()
        if "plot" in params:
            layer, pos = params["layer"], params["plot"]
            if not 0 <= layer < len(graph) or not 0 <= pos < len(graph[layer].plot_list()):
                raise BridgeError("object_not_found", "Missing graph layer or plot.")
            plot = graph[layer].plot_list()[pos]
            paint(plot, params)
            metrics = graph_metrics(ops.origin, graph)
            read_paint(plot, params, metrics["layers"][layer][pos])
        else:
            metrics = apply_style(ops.origin, graph, params["style"])
        dual = len(graph) == 2 and layer_box(graph[0]) == layer_box(graph[1]) and graph[1].label("YR") is not None
        metrics.update(page_state(graph, dual))
        return {"ref": graph_ref(ops, graph), "plot_metrics": metrics}
    elif op == "export":
        name = params.get("graph_name")
        if "source" in params:
            name = ready_source(ops, params["source"], "graph")["graph"]
        result = ops.export_file(name, params["path"], params["overwrite"],
                                 params.get("width", 0), params.get("dpi", 0))
        ref = {"kind": "artifact", "path": result["path"]}
    elif op == "slice":
        return slice_sheet(ops, params)
    else:
        raise BridgeError("unsupported_method", "Unknown L2 operation.")
    return {"ref": ref}


def set_png_dpi(path: Path, dpi: int):
    blob = path.read_bytes()
    idx = 8
    ppm = round(dpi / 0.0254)
    chunk = b"pHYs" + struct.pack(">IIB", ppm, ppm, 1)
    density = struct.pack(">I", 9) + chunk + struct.pack(">I", zlib.crc32(chunk))
    while idx + 12 <= len(blob):
        length = struct.unpack_from(">I", blob, idx)[0]
        kind = blob[idx + 4 : idx + 8]
        if kind == b"pHYs":
            path.write_bytes(blob[:idx] + density + blob[idx + 12 + length :])
            return
        if kind == b"IDAT":
            path.write_bytes(blob[:idx] + density + blob[idx:])
            return
        idx += 12 + length
    raise BridgeError("graph_export_failed", "PNG data chunk is missing.")


def reviewed_native(ops, params, execute):
    """Re-read live bindings immediately before the approved one-shot operation."""
    ops.sync_project()
    op = ops.origin
    sources = params["sources"]
    name = params["function"]
    if not re.fullmatch("[a-zA-Z][a-zA-Z0-9_]{0,63}", name):
        raise BridgeError("invalid_request", "Invalid native name.")
    before = ops.snapshot({"scope":"project"})
    if before["truncated"]:
        raise BridgeError("size_limit", "Use a smaller, isolated project.")
    existing = {g.name for g in op.pages("g")}
    w = None
    bindings = []
    fields = []
    if params.get("xy"):
        w = get_sheet(ops, sources[0], "wks")
        x,y = params["columns"]
        if min(x,y)<0 or max(x,y)>=w.cols or w.rows>100000:
            raise BridgeError("invalid_request", "Invalid native columns.")
        address = w.lt_range(False)
        if not re.fullmatch(r"\[[A-Za-z][A-Za-z0-9_]*\]\d+", address):
            raise BridgeError("invalid_request","Expected simple workbook short name.")
        fields.append(f'{params["xy"]}:={address}!({x+1},{y+1})')
        bindings = [w.to_list(x),w.to_list(y)]
    else:
        names = [ready_source(ops,s,"graph")["graph"] for s in sources]
        if set(names)!=existing or len(names)!=len(existing):
            raise BridgeError("stale_reference", "Graph selection must match all graph pages in a disposable project.")
        bindings = [graph_metrics(op,op.find_graph(n)) for n in names]
    import sys
    template = params.get("template")
    definitions = [Path(template)] if template else list((Path(sys.executable).parent/"X-Functions").rglob(name+".OXF"))
    if len(definitions)!=1 or hashlib.sha256(definitions[0].read_bytes()).hexdigest()!=params["definition"]:
        raise BridgeError("definition_changed","Installed definition differs from the reviewed version.")
    for key,value in sorted((params.get("args") or {}).items()):
        if not re.fullmatch("[a-zA-Z][a-zA-Z0-9_]*",key) or not re.fullmatch(r"[A-Za-z0-9_+.-]+",value):
            raise BridgeError("invalid_request","Invalid field.")
        fields.append(f"{key}:={value}")
    command = name+" "+" ".join(fields)+";"
    scope = f"{ops.project_path} / "+(w.lt_range() if w is not None else ", ".join(names))
    digest = hashlib.sha256(json.dumps([before,scope,bindings,command,params["definition"],op.lt_float("@V")],
                                        sort_keys=True,default=str).encode()).hexdigest()
    if not execute:
        return dict(digest=digest,scope=scope,project=ops.project_id,command=command)
    if digest!=params["digest"] or time.time()>=params["expires"]:
        raise BridgeError("permission_expired","Review inputs changed or approval expired.")
    if w is not None:
        w.activate()
    try:
        if template:
            graph = op.new_graph(template=template)
            graph[0].add_plot(w, colx=x, coly=y, type="line")
            graph[0].rescale()
            ok = True
        else:
            ok = op.lt_exec(command)
        op.lt_exec("doc -uw;")
        after = {g.name for g in op.pages("g")}
        added = sorted(after-existing)
        result = dict(status="unverified",created=added,removed=sorted(existing-after),
                      command=command,returned=bool(ok),unverified=["visual_quality","side_effects"])
        # Some X-Functions return false even after creating a graph.
        if not ok:
            result["unverified"].append("native_return_false")
        if len(added)==1:
            graph = op.find_graph(added[0])
            metrics = graph_metrics(op,graph)
            if template:
                metrics.update(page_state(graph))
                check_binding(metrics["layers"][0][0],w,[x,y])
            result["plot_metrics"] = metrics
            if any(metrics["layers"]):
                result.update(ref=graph_ref(ops,graph),status="observed")
        return result
    except Exception as exc:
        raise BridgeError("outcome_unknown", "Inspect project before retrying a native operation.") from exc


def fit_peak_groups(op, sheet, x, y, groups, eta):
    if not (
        numeric(eta)
        and 0 <= eta <= 1
        and isinstance(groups, list)
        and 1 <= len(groups) <= 6
        and all(
            isinstance(g, list)
            and len(g) == 4
            and all(numeric(v) and abs(v) <= 1e6 for v in g)
            and g[1] > 0
            and g[3] >= 0
            for g in groups
        )
        and 24 <= sheet.rows <= 8192
    ):
        raise BridgeError("invalid_request", "Invalid Shirley / pseudo-Voigt fit arguments.")
    ix, iy = (sheet.lt_col_index(k) - 1 for k in (x, y))
    if ix == iy or not (0 <= ix < sheet.cols and 0 <= iy < sheet.cols):
        raise BridgeError("invalid_request", "Expected two distinct columns.")
    xs, ys = sheet.to_list(ix), sheet.to_list(iy)
    if (
        len(xs) != len(ys)
        or len(xs) != sheet.rows
        or not all(numeric(v) and abs(v) < 1e12 for v in xs + ys)
        or any(a >= b for a, b in zip(xs, xs[1:]))
    ):
        raise BridgeError("invalid_request", "Expected finite aligned samples and increasing X.")
    sheet.activate()
    keys = []
    try:
        for i, v in enumerate(v for group in groups for v in group):
            key = f"mcpSeed{i}"
            op.set_lt_var(key, v)
            keys.append(key)
        op.lt_exec(f"string mcpPeakResult$ = origin_mcp_peak_groups({ix},{iy},{len(groups)},{eta:.15g})$;")
        data = json.loads(op.get_lt_str("mcpPeakResult") or "[]")
    finally:
        op.lt_exec("del -vs mcpPeakResult$;" + "".join(f"del -v {key};" for key in keys))
    if len(data) != 4 + 3 * len(groups) or not all(numeric(v) for v in data):
        raise BridgeError("fit_result_unavailable", "Peak groups did not converge.")
    return dict(
        analysis="nonlinear_fit",
        function="ShirleyVoigt",
        engine="Origin C",
        executed=True,
        iterations=data[0],
        background=data[1:3],
        sse=data[3],
        parameters=data[4:],
    )
