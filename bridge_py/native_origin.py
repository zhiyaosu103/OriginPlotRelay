import json
import math
from pathlib import Path

from server import BridgeError


def load_native_origin(origin):
    source = Path(__file__).resolve().with_name("relay_11.c")
    if not source.is_file():
        raise BridgeError("native_origin_unavailable", "The Origin C adapter is missing from this App.")
    try:
        origin.lt_exec(f'int mcpNativeGraphLoad = run.LoadOC("{source}");')
        status = origin.lt_int("mcpNativeGraphLoad")
        if status != 0 or origin.lt_int("origin_mcp_api_version()") != 11:
            raise BridgeError("native_origin_unavailable", f"Origin could not load the native adapter ({status}).")
    finally:
        origin.lt_exec("del -v mcpNativeGraphLoad;")


def plot_source(origin, layer, curve):
    origin.lt_exec(f'mcpNativeSource$ = ""; mcpNativeSource$ = origin_mcp_source({layer},{curve})$;')
    return origin.get_lt_str("mcpNativeSource") or None


def graph_metrics(origin, graph):
    origin.set_lt_str("mcpNativeGraphName", graph.name)
    try:
        origin.lt_exec("string mcpNativePlotData$ = origin_mcp_graph_plot_info()$;")
        data = origin.get_lt_str("mcpNativePlotData")
        if not data:
            raise BridgeError("graph_readback_failed", "Origin could not read the native plot format.")
        layers = json.loads(data)
        origin.lt_exec('string mcpNativeSource$ = "";')
        for i, layer in enumerate(layers):
            for j, item in enumerate(layer):
                item["source_range"] = plot_source(origin, i, j)
    finally:
        origin.lt_exec("del -vs mcpNativeGraphName$; del -vs mcpNativePlotData$; del -vs mcpNativeSource$;")
    for layer, plots in zip(graph, layers, strict=True):
        for plot, metrics in zip(layer.plot_list(), plots, strict=True):
            if metrics["plot_type"] == 240:
                metrics["symbol_kind"]=plot.symbol_kind
            size = plot.symbol_size
            metrics["symbol_size_pt"] = (
                size if metrics["plot_type"] != 136 and math.isfinite(size) and size > 0 else None
            )
    return {"layers": layers}


def apply_style(origin, graph, style):
    symbol_size = style.get("symbol_size_pt", 0)
    line_width = style.get("line_width_pt", 0)
    origin.set_lt_str("mcpNativeGraphName", graph.name)
    try:
        origin.lt_exec(
            f"double mcpNativeSymbolSize = {symbol_size:.12g}; double mcpNativeLineWidth = {line_width:.12g};"
            "int mcpNativePlotApplied = origin_mcp_apply_graph_style();"
        )
        if origin.lt_int("mcpNativePlotApplied") != 1:
            raise BridgeError("graph_style_failed", "Origin could not apply the graph page theme.")
    finally:
        origin.lt_exec(
            "del -vs mcpNativeGraphName$; del -v mcpNativePlotApplied;"
            "del -v mcpNativeSymbolSize; del -v mcpNativeLineWidth;"
        )
    if style.get("font_family") == "Arial":
        title, tick = style["axis_title_size_pt"], style["tick_label_size_pt"]
        for layer in graph:
            for axis in ("x", "y"):
                layer.lt_exec(
                    f"layer.{axis}.label.font=font(Arial); layer.{axis}.ticklabel.font=font(Arial);"
                    f"layer.{axis}.label.pt={title:d}; layer.{axis}.ticklabel.pt={tick:d};"
                )
            if style.get("hide_legend") and (legend := layer.label("Legend")) is not None:
                legend.show = False
    return graph_metrics(origin, graph)


def write_matrix_json(origin, matrix, values):
    # A LabTalk string may truncate large JSON arrays. Use the native double matrix
    # API and compare every cell, including masked cells, before issuing a ref.
    obj = matrix.obj.MatrixObjects(0)
    rows, cols = len(values), len(values[0])
    missing = -1e200  # outside the validated finite input range
    masked = any(None in row for row in values)
    data = [[missing if v is None else v for v in row] for row in values]
    if not obj.SetData(data, 0, 0):
        raise BridgeError(
            "matrix_write_failed", f"Origin rejected {rows}x{cols} cells.", "check dimensions and missing values"
        )
    if masked:
        origin.set_lt_str("mcpNativeMatrixBook", matrix.get_book().name)
        try:
            origin.lt_exec(
                f"int mcpNativeMatrixSheet = {matrix.index()+1};int mcpMasked = origin_mcp_matrix_mask();"
            )
            if origin.lt_int("mcpMasked") != sum(row.count(None) for row in values):
                raise BridgeError("matrix_mask_failed", "Native missing-cell count differs from input.")
        finally:
            origin.lt_exec("del -vs mcpNativeMatrixBook$; del -v mcpNativeMatrixSheet; del -v mcpMasked;")
    actual = obj.GetData(0, 0, rows - 1, cols - 1)
    if len(actual) != rows or any(len(row) != cols for row in actual):
        raise BridgeError(
            "matrix_readback_failed", "Matrix dimensions changed.", "check source row and column counts"
        )
    for r, row in enumerate(actual):
        for c, got in enumerate(row):
            want = values[r][c]
            if want is None:
                if got is None or got == -1.23456789e-300 or math.isnan(got):
                    continue
            elif got is not None and math.isclose(got, want, rel_tol=1e-12, abs_tol=1e-12):
                continue
            raise BridgeError(
                "matrix_readback_failed", f"Native matrix differs at [{r},{c}].", "check mask and numeric precision"
            )


def set_matrix_missing(origin, matrix, index, missing):
    origin.set_lt_str("mcpNativeMatrixBook", matrix.get_book().name)
    try:
        origin.lt_exec(
            f"int mcpNativeMatrixSheet = {matrix.index() + 1};"
            f"int mcpNativeMatrixMissing = origin_mcp_matrix_missing({index:d}, {missing:.17g});"
        )
        if origin.lt_int("mcpNativeMatrixMissing") != 1:
            raise BridgeError("matrix_write_failed", "Origin could not set the matrix missing value.")
    finally:
        origin.lt_exec("del -vs mcpNativeMatrixBook$; del -v mcpNativeMatrixSheet; del -v mcpNativeMatrixMissing;")
