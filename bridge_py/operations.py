from __future__ import annotations

import importlib.metadata
import math
import os
import platform
import re
import struct
import sys
import tempfile
import uuid
import time
from itertools import islice
from pathlib import Path

from server import BridgeError
from excel import import_excel
import l2
from native_origin import load_native_origin

PRIMITIVES = {"create_worksheet", "state_snapshot", "call_client", "l2_step"}
MAX_WINDOWS = 128
MAX_LAYERS = 32
MAX_OBJECTS = 64
STEP_ID = re.compile(r"[a-zA-Z0-9_-]{1,80}")
STEP_REF = re.compile(r"\$([a-zA-Z0-9_-]{1,80})\.([a-zA-Z0-9_.-]{1,120})")
GUARDED_EXPORT = "guarded_export_png"
GUARDED_FIT = "guarded_nonlinear_fit"
GUARDED_PEAKS = "guarded_peak_find"
NATIVE_CSV = "import_prepared_csv"
NATIVE_EXCEL = "import_native_excel"
NATIVE_LINEAR = "native_linear_fit"
NATIVE_SCALAR = "native_scalar_query"
NATIVE_PLOT = "native_plot_range"
NATIVE_CLONE = "native_clone_csv"
NATIVE_CORE = {NATIVE_LINEAR, NATIVE_SCALAR, NATIVE_PLOT}
WORKSHEET_ACTIONS = {"filter_rows", "write_worksheet"}
NATIVE_ANALYSES = {
    "correlation": ("corrcoef", "irng"),
    "descriptive_stats": ("moments", "ix"),
    "differentiate": ("differentiate", "iy"),
    "fft": ("fft1", "ix"),
    "ifft": ("ifft1", "ix"),
    "integrate": ("integ1", "iy"),
    "interpolate": ("interp1xy", "iy"),
    "normalize": ("normalize", "iy"),
    "polynomial_fit": ("fitpoly", "iy"),
    "smooth": ("smooth", "iy"),
    "ttest_one_sample": ("ttest1", "irng"),
    "ttest_paired": ("ttestpair", "irng"),
    "ttest_two_sample": ("ttest2", "irng"),
}
MOMENTS_OUTPUTS = {"mean": "Mean", "sd": "StandardDeviation", "se": "StandardError", "n": "N",
                   "sum": "Sum", "skewness": "Skewness", "kurtosis": "Kurtosis", "cv": "CoefficientOfVariation"}
TTEST_OUTPUTS = {"stat": "Statistic", "df": "DF", "prob": "PValue", "lcl": "LowerCL", "ucl": "UpperCL"}
SCALAR_QUERY = re.compile(r"\s*type\s+(@V|@X|[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+))\s*;?\s*", re.I)
XY_RANGE = re.compile(r"(\[[a-zA-Z0-9_]+\][a-zA-Z0-9_]+)!?\(([a-zA-Z0-9]+),([a-zA-Z0-9]+)\)")
PLOT_TEMPLATES = {"line": "Line", "line_symbol": "LineSymb", "scatter": "Scatter", "column": "Column"}
PLOT_NATIVE_TYPES = {"line": "l", "line_symbol": 202, "scatter": "s", "column": "c"}
CSV_STAGE = re.compile(r"origin-mcp-csv-[0-9]+\.ready\.csv")
FIT_FUNCTIONS = {"ExpDec1": ("y0", "A1", "t1"), "Gauss": ("y0", "xc", "w", "A"), "Lorentz": ("y0", "xc", "w", "A")}
ANALYSIS_SHEET = re.compile(r"(\[[A-Za-z0-9_]+\])?[A-Za-z0-9_]+")
INVALID = "invalid_request"


class Operations:
    def __init__(self, origin):
        self.origin = origin
        self.project_path = None
        self.project_id = uuid.uuid4().hex
        self.native_origin_loaded = False
        self.native_origin_error = None
        self.native_clone_loaded = False

    def initialize_native_origin(self):
        if self.native_origin_loaded or self.native_origin_error:
            return
        started = time.monotonic()
        try:
            load_native_origin(self.origin)
            self.native_origin_loaded = True
            self.native_clone_loaded = self.origin.lt_float("@V") >= 10.4
        except BridgeError as exc:
            self.native_origin_error = exc
        finally:
            self.init_ms = round((time.monotonic() - started) * 1000, 2)

    def require_native_origin(self):
        if not self.native_origin_loaded:
            raise self.native_origin_error or BridgeError("native_origin_unavailable", "The native Origin adapter is unavailable.")

    def runtime(self):
        origin_version = self.origin.lt_float("@V")
        baseline_verified = 10.4 <= origin_version < 10.5 and sys.version_info[:2] == (3, 14)
        info = {
            "origin_pid": os.getpid(), "bridge_version": "11.0.0",
            "native_init": {"ms": getattr(self, "init_ms", None), "loaded": self.native_origin_loaded,
                            "error": str(self.native_origin_error) if self.native_origin_error else None},
            "origin_version": str(origin_version),
            "python_version": platform.python_version(),
            "originpro_version": importlib.metadata.version("originpro"),
            "baseline_verified": baseline_verified,
            "capabilities": sorted(PRIMITIVES | NATIVE_CORE | self.native_capabilities() | {
                "batch_exec", "submit_task", "task_status", "cancel_task", GUARDED_EXPORT, GUARDED_FIT,
                GUARDED_PEAKS, NATIVE_CSV, NATIVE_EXCEL, "l2_workflow", "graph_export_svg",
            }),
        }
        if not baseline_verified:
            info["compatibility_note"] = (
                "OriginPro 2027 (10.4.x) with embedded Python 3.14 is the verified baseline; "
                "other OriginPro versions are untested and unguaranteed."
            )
        return info

    def native_capabilities(self):
        if not self.native_origin_loaded:
            return set()
        capabilities = {"project_copy_opju", "shirley_voigt_v1", "l2_tracks_v1", "native_review_v1", "l2_composite_layers", "l2_native_graph_v3", "l2_native_graph_v2", "l2_matrix_json"}
        if self.native_clone_loaded:
            capabilities.add(NATIVE_CLONE)
        return capabilities

    def batch_steps(self, params):
        steps = params.get("steps")
        if not isinstance(steps, list) or not 1 <= len(steps) <= 64:
            raise BridgeError(INVALID, "Batch requires between 1 and 64 steps.")
        seen = set()
        for step in steps:
            if not isinstance(step, dict) or not isinstance(step.get("params"), dict):
                raise BridgeError(INVALID, "Every step must have a method and parameters object.")
            step_id, method = step.get("step_id"), step.get("method")
            if not isinstance(step_id, str) or not STEP_ID.fullmatch(step_id) or step_id in seen:
                raise BridgeError(INVALID, "Batch step IDs must be valid and unique.")
            if not isinstance(method, str) or method not in PRIMITIVES:
                raise BridgeError("unsupported_method", "The batch contains an unsupported method.")
            if method == "call_client":
                self.client_method(step["params"])
            if method == "l2_step" and step["params"].get("op") not in l2.L2_OPERATIONS:
                raise BridgeError(INVALID, "Invalid L2 operation.")
            seen.add(step_id)
        return steps

    def resolve(self, value, completed):
        if isinstance(value, list):
            return [self.resolve(item, completed) for item in value]
        if isinstance(value, dict):
            return {key: self.resolve(item, completed) for key, item in value.items()}
        match = STEP_REF.fullmatch(value) if isinstance(value, str) else None
        if match is None:
            return value
        step_id, path = match.groups()
        result = next((step["result"] for step in completed if step["step_id"] == step_id), None)
        for key in path.split("."):
            if not isinstance(result, dict) or key not in result:
                raise BridgeError(INVALID, f"Unknown reference: {value}")
            result = result[key]
        return result

    def invoke(self, method, params):
        if method in ("native_preview", "native_execute"):
            return l2.reviewed_native(self, params, method == "native_execute")
        if method == "state_snapshot":
            return self.snapshot(params)
        if method == "create_worksheet":
            return self.create_worksheet(params)
        if method == "call_client":
            return self.call_client(params)
        if method == "l2_step":
            return l2.invoke(self, params)
        raise BridgeError("unsupported_method", "The requested bridge method is not available.")

    def create_worksheet(self, params):
        name, columns = params.get("name"), params.get("columns")
        if not isinstance(name, str) or not 1 <= len(name) <= 80 or not isinstance(columns, list):
            raise BridgeError(INVALID, "Expected a worksheet name and a columns array.")
        if not 1 <= len(columns) <= 8:
            raise BridgeError(INVALID, "The native worksheet primitive accepts 1–8 columns.")
        for col in columns:
            if not isinstance(col, dict):
                raise BridgeError(INVALID, "Column definitions must be objects.")
            label, axis, data = col.get("label"), col.get("axis"), col.get("values")
            if not isinstance(label, str) or len(label) > 80 or axis not in ("X", "Y"):
                raise BridgeError(INVALID, "Expected a column label and X or Y designation.")
            if not isinstance(data, list) or not 1 <= len(data) <= 1024 or not all(
                type(value) in (int, float) and abs(value) <= 1e100 and math.isfinite(value) for value in data
            ):
                raise BridgeError(INVALID, "Each column needs 1–1024 finite numeric values.")
        sheet = self.origin.new_sheet("w", lname=name)
        for index, col in enumerate(columns):
            sheet.from_list(index, col["values"], lname=col["label"], axis=col["axis"])
        window = f"wks:{sheet.get_book().name}"
        return {"ref": f"ref:{window}:{sheet.index() + 1}", "window_key": window}

    def client_method(self, params):
        method = params.get("method")
        if not isinstance(method, str):
            raise BridgeError(INVALID, "Expected an Origin action name.")
        if not isinstance(params.get("args", []), list) or not isinstance(params.get("kwargs", {}), dict):
            raise BridgeError(INVALID, "Origin args must be an array and kwargs an object.")
        if method == GUARDED_EXPORT:
            values = params.get("kwargs", {})
            if params.get("args") or set(values) != {"graph_name", "path", "overwrite", "width"}:
                raise BridgeError(INVALID, "Expected explicit graph name, PNG path, overwrite and width.")
            return method
        if method == NATIVE_CSV:
            values = params.get("kwargs", {})
            required = {"path", "rows", "cols", "last_nonempty_row"}
            if params.get("args") or not required <= values.keys() or values.keys() - required - {"book_name", "sheet_name"}:
                raise BridgeError(INVALID, "Expected a staged CSV path, dimensions and optional worksheet names.")
            return method
        if method == NATIVE_EXCEL:
            values = params.get("kwargs", {})
            required = {"path", "excel_sheet"}
            if params.get("args") or not required <= values.keys() or values.keys() - required - {"book_name", "sheet_name"}:
                raise BridgeError(INVALID, "Expected an Excel path, a worksheet selector and optional target names.")
            return method
        if method in {GUARDED_FIT, GUARDED_PEAKS, NATIVE_CLONE, "run_analysis"} | NATIVE_CORE | WORKSHEET_ACTIONS | l2.MATRIX_ACTIONS.keys():
            if params.get("args"):
                raise BridgeError(INVALID, "Native actions require named arguments.")
            return method
        raise BridgeError("unsupported_method", "The Origin action is not available.")

    def call_client(self, params):
        method = self.client_method(params)
        if method == GUARDED_EXPORT:
            return {"value": self.export_png(**params["kwargs"])}
        if method == GUARDED_FIT:
            return {"value": self.nonlinear_fit(**params["kwargs"])}
        if method == GUARDED_PEAKS:
            return {"value": self.peak_find(params["kwargs"])}
        if method == NATIVE_LINEAR:
            return {"value": self.linear_fit(params["kwargs"])}
        if method == NATIVE_SCALAR:
            return {"value": self.scalar_query(**params["kwargs"])}
        if method == NATIVE_PLOT:
            return {"value": self.plot_range(**params["kwargs"])}
        if method == NATIVE_CLONE:
            return self.clone_csv(**params["kwargs"])
        if method == "filter_rows":
            self.sync_project()
            return l2.filter_worksheet(self, **params["kwargs"])
        if method == "write_worksheet":
            self.sync_project()
            return l2.write_worksheet(self, **params["kwargs"])
        if method in l2.MATRIX_ACTIONS:
            return {"value": l2.MATRIX_ACTIONS[method](self, **params["kwargs"])}
        if method == "run_analysis":
            return {"value": self.run_analysis(params["kwargs"])}
        if method == NATIVE_CSV:
            sheet = self.import_prepared_csv(**params["kwargs"])
            return {"value": {"__origin_mcp_type__": "WorksheetRef", "data": {
                "book_name": sheet.get_book().name, "sheet_name": sheet.name, "columns": sheet.get_labels(),
                "rows": params["kwargs"]["rows"],
            }}}
        if method == NATIVE_EXCEL:
            self.sync_project()
            sheet, chosen = import_excel(self.origin, **params["kwargs"])
            cols = sheet.cols
            labels = [sheet.get_label(col)[:256] for col in range(min(cols, 128))]
            return {"value": {"__origin_mcp_type__": "WorksheetRef", "data": {
                "book_name": sheet.get_book().name, "sheet_name": sheet.name, "columns": labels,
                "rows": sheet.rows, "cols": cols, "excel_sheet": chosen, "columns_truncated": cols > len(labels),
            }}, "target": l2.sheet_ref(self, sheet)}
        raise BridgeError("unsupported_method", "The Origin action is not available.")

    def import_prepared_csv(self, path, rows, cols, last_nonempty_row, book_name=None, sheet_name=None):
        if (not isinstance(path, str) or type(rows) is not int or type(cols) is not int
                or not 1 <= rows <= 100_000 or not 1 <= cols <= 256 or rows * cols > 1_000_000
                or type(last_nonempty_row) is not int or not 0 <= last_nonempty_row <= rows
                or any(name is not None and not isinstance(name, str) for name in (book_name, sheet_name))):
            raise BridgeError(INVALID, "Invalid staged CSV dimensions or worksheet names.")
        ready = Path(path)
        if not ready.is_absolute() or not CSV_STAGE.fullmatch(ready.name):
            raise BridgeError(INVALID, "The CSV was not staged by the Daemon.")
        claimed = ready.with_name(ready.name.removesuffix(".ready.csv") + ".importing.csv")
        try:
            ready.rename(claimed)
        except OSError:
            raise BridgeError("csv_stage_unavailable", "The staged CSV could not be claimed.", "retry the import") from None
        try:
            sheet = self.csv_target(book_name, sheet_name)
            names = sheet.name, sheet.lname, sheet.get_book().lname
            connector = self.origin.Connector(sheet, "CSV", keep_DC=False)
            try:
                connector.source = str(claimed)
                settings = connector.settings()
                settings["mainheader"] = 0
                settings["heading"] = 1
                settings["unit"] = 0
                sheet.set_str("DC.Script", "")
                connector.imp()
            finally:
                del connector
            sheet.name, sheet.lname, sheet.get_book().lname = names
            if sheet.cols != cols or not last_nonempty_row <= sheet.rows <= rows:
                raise BridgeError("csv_import_mismatch",
                                  f"Origin read {sheet.rows} rows and {sheet.cols} columns; expected {rows} and {cols}.",
                                  "inspect the target worksheet")
            return sheet
        finally:
            claimed.unlink(missing_ok=True)

    def csv_target(self, book_name, sheet_name):
        sheet = self.find_worksheet(book_name, sheet_name) if book_name or sheet_name else None
        if sheet is None:
            sheet = self.origin.new_sheet("w", lname=book_name or "")
            if sheet_name:
                try:
                    sheet.name = sheet_name
                except (RuntimeError, ValueError):
                    sheet.lname = sheet_name
        return sheet

    def find_worksheet(self, book_name, sheet_name):
        if not book_name and not sheet_name:
            return self.origin.find_sheet("w")
        ref = f"[{book_name}]{sheet_name}" if book_name and sheet_name else book_name or sheet_name
        sheet = self.origin.find_sheet("w", ref)
        if sheet is not None:
            return sheet
        for book in self.origin.pages("w"):
            if (book_name or sheet_name) not in (book.name, book.lname) or not len(book):
                continue
            if not (book_name and sheet_name):
                return book[0]
            return next((sheet for sheet in book if sheet_name in (sheet.name, sheet.lname)), None)
        return None

    def clone_csv(self, book_name, files, sheet_name=None):
        self.require_native_origin()
        self.sync_project()
        if not self.native_clone_loaded:
            raise BridgeError("native_clone_unavailable", "This Origin build has not been verified for noninteractive clone import.")
        if (not isinstance(book_name, str) or not re.fullmatch(r"[A-Za-z0-9_]+", book_name)
                or not isinstance(files, list) or not 1 <= len(files) <= 4
                or any(not isinstance(path, str) or not Path(path).is_absolute() or Path(path).suffix.lower() != ".csv" for path in files)):
            raise BridgeError(INVALID, "Expected a workbook short name and up to four local CSV paths.")
        prototype = self.origin.find_book("w", book_name)
        if prototype is None:
            raise BridgeError("object_not_found", "The prototype workbook is unavailable.")
        connected = [sheet for sheet in prototype if sheet.get_int("HasDC") == 1 and sheet.has_DC() == "csv"]
        if len(connected) != 1 or sheet_name is not None and sheet_name not in (connected[0].name, connected[0].lname):
            raise BridgeError("clone_prototype_invalid", "The prototype must have one CSV Connector on the selected sheet.")
        if connected[0].get_str("DC.Script").strip():
            raise BridgeError("clone_prototype_invalid", "Use a prototype CSV Connector without a post-import script.")
        active = self.origin.get_lt_str("%H"), self.origin.lt_int("page.active")
        receipts = []
        targets = []
        self.origin.set_lt_str("mcpNativeCloneBook", prototype.name)
        old_sparks = self.origin.lt_int("@IMPS")
        sources = [f"mcpNativeCloneSource{i}" for i in range(1, len(files) + 1)]
        try:
            self.origin.po.LT_set_var("@IMPS", 0)
            for symbol, path in zip(sources, files, strict=True):
                self.origin.set_lt_str(symbol, path)
            self.origin.lt_exec(f"int mcpNativeCloneCount = {len(files)}; int mcpNativeCloneSheet = {connected[0].index() + 1};"
                                "string mcpNativeCloneResult$ = origin_mcp_clone_csv()$;")
            names = [name for name in self.origin.get_lt_str("mcpNativeCloneResult").split(",") if name]
            if len(names) != len(files) or len(set(names)) != len(files):
                raise BridgeError("clone_import_failed", f"Origin read back {len(names)} workbooks for {len(files)} CSVs.",
                                  "inspect the project diff for previously created clones")
            for name in names:
                clone = self.origin.find_book("w", name)
                if clone is None or clone.name == prototype.name:
                    raise BridgeError("clone_import_failed", "Origin did not return a distinct clone workbook.")
                sheet = clone[connected[0].index()]
                if sheet.rows == 0:
                    raise BridgeError("clone_import_failed", "The cloned CSV worksheet is empty.", "inspect the cloned workbook")
                receipts.append({"book_name": clone.name, "sheet_name": sheet.name,
                                 "rows": sheet.rows, "cols": sheet.cols})
                targets.append(l2.sheet_ref(self, sheet))
        finally:
            self.origin.po.LT_set_var("@IMPS", old_sparks)
            self.origin.lt_exec("del -vs mcpNativeCloneBook$; del -v mcpNativeCloneCount; del -v mcpNativeCloneSheet; del -vs mcpNativeCloneResult$;"
                                + "".join(f"del -vs {symbol}$;" for symbol in sources))
        after = self.origin.get_lt_str("%H"), self.origin.lt_int("page.active")
        return {"value": {"count": len(receipts), "worksheets": receipts, "focus_preserved": active == after,
                          "focus_before": active, "focus_after": after}, "targets": targets}

    def nonlinear_fit(self, worksheet, x_col, y_col, function, groups=None, eta=None):
        if (
            not isinstance(worksheet, str) or not ANALYSIS_SHEET.fullmatch(worksheet)
            or not isinstance(function, str) or (function not in FIT_FUNCTIONS and function != "ShirleyVoigt")
        ):
            raise BridgeError(INVALID, "Use a concrete worksheet and a built-in fitting function.")
        for col in (x_col, y_col):
            if not (type(col) is int and 0 <= col < 256 or isinstance(col, str) and re.fullmatch(r"[A-Za-z0-9_]{1,32}", col)):
                raise BridgeError(INVALID, "Invalid fit column identifier.")
        sheet = self.origin.find_sheet("w", worksheet)
        if sheet is None or not 4 <= sheet.rows <= 100_000:
            raise BridgeError(INVALID, "Fit requires an existing worksheet with 4–100,000 rows.")
        if function == "ShirleyVoigt":
            self.require_native_origin()
            return l2.fit_peak_groups(self.origin, sheet, x_col, y_col, groups, eta)
        fitter = self.origin.NLFit(function)
        fitter.set_data(sheet, x_col, y_col)
        fitter.fit(100)
        raw = fitter.result()
        fields = {}
        for name in FIT_FUNCTIONS[function]:
            value = raw.get(name)
            if isinstance(value, dict):
                value = value.get("Value", value.get("value"))
            if l2.numeric(value):
                fields[name] = value
        if len(fields) != len(FIT_FUNCTIONS[function]):
            raise BridgeError("fit_result_unavailable", "Origin did not return numeric fit parameters.", "verify the input data and function")
        return {"analysis": "nonlinear_fit", "function": function, "executed": True, "parameters": fields}

    def analysis_range(self, args):
        worksheet = args.get("worksheet")
        if not isinstance(worksheet, str) or not ANALYSIS_SHEET.fullmatch(worksheet):
            raise BridgeError(INVALID, "Use an explicit worksheet reference.")
        sheet = self.origin.find_sheet("w", worksheet)
        if sheet is None or not 2 <= sheet.rows <= 100_000:
            raise BridgeError(INVALID, "Analysis requires an existing worksheet with 2–100,000 rows.")
        x, y = args.get("x_col"), args.get("y_col")
        for col in (y,) if x is None else (x, y):
            if not (type(col) is int and 0 <= col < sheet.cols
                    or isinstance(col, str) and re.fullmatch(r"[A-Za-z0-9_]{1,32}", col)
                    and sheet.obj.FindCol(col) is not None):
                raise BridgeError(INVALID, "Use a valid data column on the worksheet.")
        return sheet.to_col_range(y) if x is None else sheet.to_xy_range(x, y, "")

    def linear_fit(self, args):
        source = self.analysis_range(args)
        script = f"fitlr iy:={source};"
        success = self.origin.lt_exec(script)
        slope, intercept = (self.origin.lt_float(key) for key in ("fitlr.b", "fitlr.a"))
        if not success or not all(l2.numeric(value) for value in (slope, intercept)):
            raise BridgeError("fit_result_unavailable", "Origin did not return finite linear-fit coefficients.",
                              "check the worksheet and selected columns")
        return {"analysis": "linear_fit", "script": script, "executed": True, "result": True,
                "parameters": [{"name": "Intercept", "value": intercept}, {"name": "Slope", "value": slope}],
                "metrics": {}, "sections": {}, "warnings": [], "warning": ""}

    def run_analysis(self, args):
        analysis = args.get("analysis")
        if analysis not in NATIVE_ANALYSES or args.get("options") or args.get("output_sheet") is not None or args.get("include_output"):
            raise BridgeError(INVALID, "Use a supported native analysis with default options.")
        function, input_name = NATIVE_ANALYSES[analysis]
        if analysis in {"correlation", "ttest_two_sample", "ttest_paired"} and args.get("x_col") is None:
            raise BridgeError(INVALID, "This analysis requires two worksheet columns.")
        stats = analysis == "descriptive_stats"
        one_sample = analysis == "ttest_one_sample"
        source = self.analysis_range(dict(args, x_col=None) if stats or one_sample else args)
        base = f"{function} {input_name}:={source}"
        parameters = []
        columns = (MOMENTS_OUTPUTS if stats else TTEST_OUTPUTS if analysis.startswith("ttest_")
                   else {"area": "Area"} if analysis == "integrate" else {})
        metrics, sections = {}, {}
        if analysis == "polynomial_fit":
            prefix = f"mcp{uuid.uuid4().hex[:8]}"
            coef, err = prefix + "coef", prefix + "err"
            marker = 1.234567890123e200
            initial = "{" + ",".join([f"{marker:.16g}"] * 3) + "}"
            script = f"{base} polyorder:=2 coef:={coef} err:={err};"
            try:
                self.origin.lt_exec(f"dataset {coef}={initial}; dataset {err}={initial};")
                success = bool(self.origin.lt_exec(script))
                for index, name in enumerate(("Intercept", "B1", "B2"), 1):
                    value = self.origin.lt_float(f"{coef}[{index}]")
                    stderr = self.origin.lt_float(f"{err}[{index}]")
                    if l2.numeric(value) and value != marker:
                        parameter = {"name": name, "value": value}
                        if l2.numeric(stderr) and stderr != marker:
                            parameter["stderr"] = stderr
                        parameters.append(parameter)
                success = success and len(parameters) == 3
            finally:
                self.origin.lt_exec(f"del {coef}; del {err};")
        elif columns:
            prefix = f"mcp{uuid.uuid4().hex[:8]}"
            variables = {key: prefix + key for key in columns}
            script = base + " " + " ".join(f"{key}:={var}" for key, var in variables.items()) + ";"
            marker = 1.234567890123e200
            try:
                self.origin.lt_exec("".join(f"double {var} = {marker:.16g};" for var in variables.values()))
                success = bool(self.origin.lt_exec(script))
                for key, var in variables.items():
                    value = self.origin.lt_float(var)
                    if l2.numeric(value) and value != marker:
                        metrics[columns[key]] = value
                expected = "N" if stats else "Area" if analysis == "integrate" else "PValue"
                success = success and expected in metrics
                if analysis != "integrate":
                    sections["moments_variables" if stats else "scalar_variables"] = variables
            finally:
                self.origin.lt_exec("".join(f"del -v {var};" for var in variables.values()))
        else:
            script = base + ";"
            success = bool(self.origin.lt_exec(script))
        warning = "" if success else "Origin did not complete this analysis command."
        return {"analysis": analysis, "script": script, "executed": success, "result": success,
                "parameters": parameters, "metrics": metrics, "sections": sections, "warnings": [warning] if warning else [],
                "warning": warning}

    def scalar_query(self, script, capture_log=False):
        match = SCALAR_QUERY.fullmatch(script) if isinstance(script, str) else None
        if not match or type(capture_log) is not bool:
            raise BridgeError(INVALID, "Only noninteractive scalar type queries are admitted.")
        token = match[1].upper()
        value = self.origin.lt_float(token) if token.startswith("@") else float(token)
        result = {"result": True, "value": value if l2.numeric(value) else None}
        if capture_log:
            result["message_log"] = {"captured": True, "source": "Origin scalar readback", "line_count": 1,
                                     "lines": [str(value) if l2.numeric(value) else "--"]}
        return result

    def plot_range(self, data_range, template="line", plot_type="?", graph_name=None, title=None,
                   x_label=None, y_label=None, export_path=None):
        match = XY_RANGE.fullmatch(data_range) if isinstance(data_range, str) else None
        if not match or template not in PLOT_TEMPLATES or plot_type not in {*PLOT_NATIVE_TYPES, "?"} or export_path is not None:
            raise BridgeError(INVALID, "Expected a bounded XY range, a built-in plot type, and no export path.")
        source = self.origin.find_sheet("w", match[1])
        if source is None:
            raise BridgeError("object_not_found", "The plot worksheet does not exist.")
        cols = []
        for value in match.groups()[1:]:
            if value.isdecimal():
                index = int(value) - 1
            else:
                col = source.obj.FindCol(value)
                index = col.GetIndex() if col is not None else -1
            if not 0 <= index < source.cols:
                raise BridgeError(INVALID, "The plot range references a missing column.")
            cols.append(index)
        graph = self.origin.find_graph(graph_name) if graph_name else None
        if graph_name and graph is None:
            graph = next((page for page in self.origin.graph_list("p") if page.lname == graph_name), None)
        if graph is None:
            graph = self.origin.new_graph(lname=graph_name or title or "", template=PLOT_TEMPLATES[template])
        else:
            for existing in graph:
                for previous in reversed(existing.plot_list()):
                    previous.remove()
        if title is not None or graph_name:
            graph.lname = title or graph_name
        layer = graph[0]
        plot = layer.add_plot(source, colx=cols[0], coly=cols[1], type=PLOT_NATIVE_TYPES[template if plot_type == "?" else plot_type])
        if plot is None:
            raise BridgeError("empty_graph_created", "Origin did not add a plot to the graph.")
        for axis, label in (("x", x_label), ("y", y_label)):
            if label is not None:
                layer.axis(axis).title = label
        layer.rescale()
        return {"__origin_mcp_type__": "GraphRef", "data": {"graph_name": graph.name, "export_path": None,
                "template": None, "style_mode": "origin_default", "requested_graph_name": None, "display_name": None}}

    def peak_find(self, args):
        worksheet, output = args.get("worksheet"), args.get("output_sheet") or "MCPPeaks"
        if (
            not isinstance(worksheet, str) or not ANALYSIS_SHEET.fullmatch(worksheet)
            or not isinstance(output, str) or not re.fullmatch(r"[A-Za-z0-9_]{1,28}", output)
        ):
            raise BridgeError(INVALID, "Use an explicit worksheet and a short output book name.")
        for key in ("x_col", "y_col"):
            col = args.get(key)
            if col is not None and not (type(col) is int and 0 <= col < 256 or isinstance(col, str) and re.fullmatch(r"[A-Za-z0-9_]{1,32}", col)):
                raise BridgeError(INVALID, "Invalid peak column identifier.")
        source = self.analysis_range(args)
        peaks = self.csv_target(output, "Peaks")
        target = peaks.lt_range()
        peaks.cols = max(peaks.cols, 3)
        if not self.origin.lt_exec(f"pkFind iy:={source} ocenter:={target}!(1) ocenter_x:={target}!(2) ocenter_y:={target}!(3);"):
            raise BridgeError("peak_find_failed", "Origin did not return a peak worksheet.", "verify the spectrum and columns")
        count = peaks.rows
        centers = peaks.to_list2(0, min(count, 16) - 1, 1, 1)[0] if count else []
        return {"analysis": "peak_find", "executed": True, "count": count, "center_x": [v for v in centers if l2.numeric(v)]}

    def export_png(self, graph_name, path, overwrite, width, dpi=0):
        if (
            not isinstance(graph_name, str) or not re.fullmatch(r"[A-Za-z0-9_]+", graph_name)
            or not isinstance(path, str) or type(overwrite) is not bool or type(width) is not int
            or not 1 <= width <= 2400 or type(dpi) is not int or dpi != 0 and not 72 <= dpi <= 1200
        ):
            raise BridgeError(INVALID, "Invalid guarded PNG export arguments.")
        target = Path(path)
        if not target.is_absolute() or target.suffix.lower() != ".png":
            raise BridgeError(INVALID, "Guarded export requires an absolute PNG path.")
        if target.exists() and not overwrite:
            raise BridgeError("overwrite_required", "The export target already exists.")
        graph = self.origin.find_graph(graph_name)
        if graph is None:
            raise BridgeError(INVALID, "The requested graph was not found.")
        page_width, page_height = graph.get_float("width"), graph.get_float("height")
        if not all(math.isfinite(x) and x > 0 for x in (page_width, page_height)):
            raise BridgeError("size_limit", "Cannot establish the graph page aspect ratio.")
        if width * (math.ceil(width * (page_height / page_width)) + 2) > 16_000_000:
            raise BridgeError("size_limit", "Projected PNG exceeds 16 million pixels.")
        with tempfile.TemporaryDirectory(prefix=".origin-export-", dir=target.parent) as directory:
            scratch = Path(directory) / "figure.png"
            graph.save_fig(str(scratch), type="png", replace=False, width=width)
            if not scratch.is_file():
                raise BridgeError("graph_export_failed", "Origin did not write the PNG.")
            with scratch.open("rb") as stream:
                header = stream.read(24)
            if len(header) != 24 or header[:8] != b"\x89PNG\r\n\x1a\n" or header[12:16] != b"IHDR":
                raise BridgeError("graph_export_failed", "Origin returned an invalid PNG.")
            actual_width, actual_height = struct.unpack(">II", header[16:24])
            if actual_width * actual_height > 16_000_000:
                raise BridgeError("size_limit", "The encoded PNG exceeds 16 million pixels.")
            size = scratch.stat().st_size
            if size > 16 * 1024 * 1024:
                raise BridgeError("size_limit", "The encoded PNG exceeds 16 MiB.")
            if dpi:
                l2.set_png_dpi(scratch, dpi)
                size = scratch.stat().st_size
            try:
                if overwrite:
                    os.replace(scratch, target)
                else:
                    os.rename(scratch, target)
            except FileExistsError:
                raise BridgeError("overwrite_required", "The export target already exists.") from None
        return {"path": str(target), "width": actual_width, "height": actual_height, "size_bytes": size}

    def export_file(self, graph_name, path, overwrite, width=0, dpi=0):
        target = Path(path)
        ext = target.suffix.lower()
        if ext == ".png":
            return self.export_png(graph_name, path, overwrite, width, dpi)
        if (not target.is_absolute() or ext not in {".svg", ".opju"}
                or type(overwrite) is not bool or width or dpi):
            raise BridgeError(INVALID, "Expected an absolute SVG or OPJU path without raster options.")
        if target.exists() and not overwrite:
            raise BridgeError("overwrite_required", "The export target already exists.")
        with tempfile.TemporaryDirectory(prefix=".origin-export-", dir=target.parent) as directory:
            scratch = Path(directory) / ("export" + ext)
            if ext == ".svg":
                if not re.fullmatch(r"[A-Za-z0-9_]+", graph_name or ""):
                    raise BridgeError(INVALID, "Expected a graph short name.")
                graph = self.origin.find_graph(graph_name)
                if graph is None:
                    raise BridgeError("object_not_found", "The requested graph was not found.")
                graph.save_fig(str(scratch), type="svg", replace=False)
                if not scratch.is_file() or scratch.stat().st_size > 32 * 1024 * 1024:
                    raise BridgeError("graph_export_failed", "No SVG or output exceeds 32 MiB.")
                from xml.etree import ElementTree
                if ElementTree.parse(scratch).getroot().tag != "{http://www.w3.org/2000/svg}svg":
                    raise BridgeError("graph_export_failed", "Origin returned an invalid SVG.")
            else:
                self.require_native_origin()
                # Saving a copy must not redirect future saves or clear the modified flag.
                def project_path():
                    self.origin.lt_exec("string mcpCurrentCopyPath$ = origin_mcp_project_path()$;")
                    try:
                        return self.origin.get_lt_str("mcpCurrentCopyPath")
                    finally:
                        self.origin.lt_exec("del -vs mcpCurrentCopyPath$;")
                current = project_path()
                if current and Path(current).resolve() == target.resolve():
                    raise BridgeError(INVALID, "Choose a path other than the open project.")
                modified = self.origin.lt_int("origin_mcp_modified()")
                self.origin.set_lt_str("mcpProjectCopyPath", str(scratch))
                # Do not lock the new, private scratch copy. Restore Origin's
                # setting before checking or publishing it, including on error.
                lock_mode = self.origin.lt_int("@OE")
                try:
                    self.origin.lt_exec("@OE=1;")
                    ok = self.origin.lt_int("origin_mcp_project_copy()")
                finally:
                    self.origin.lt_exec(f"@OE={lock_mode};")
                    self.origin.lt_exec("del -vs mcpProjectCopyPath$;")
                if not ok or not scratch.is_file() or scratch.stat().st_size < 64:
                    raise BridgeError("project_export_failed", "Origin could not save the project copy.")
                if project_path() != current:
                    raise BridgeError("project_changed", "The project filename changed during export.")
                if self.origin.lt_int("origin_mcp_modified()") != modified:
                    raise BridgeError("project_changed", "Inspect the current project before continuing.")
                with scratch.open("rb") as stream:
                    if stream.read(5) != b"CPYUA":
                        raise BridgeError("project_export_failed", "Invalid OPJU signature.")
            try:
                (os.replace if overwrite else os.rename)(scratch, target)
            except FileExistsError:
                raise BridgeError("overwrite_required", "The export target already exists.") from None
        return {"path": str(target)}

    def sync_project(self):
        path = self.origin.get_lt_str("%X%G")
        if path != self.project_path:
            self.project_path = path
            self.project_id = uuid.uuid4().hex

    def snapshot(self, params):
        scope = params.get("scope")
        if scope not in ("project", "windows"):
            raise BridgeError(INVALID, "Use snapshot scope project or windows.")
        keys = params.get("window_keys", [])
        if scope == "windows" and (
            not isinstance(keys, list) or not 1 <= len(keys) <= MAX_WINDOWS
            or not all(isinstance(key, str) and 0 < len(key) <= 128 for key in keys)
        ):
            raise BridgeError(INVALID, "Window scope requires 1–128 window keys.")
        self.sync_project()
        windows, truncated = [], False
        for kind, origin_type in (("wks", "w"), ("mat", "m"), ("graph", "g")):
            for page in self.origin.pages(origin_type):
                key = f"{kind}:{page.name}"
                if scope == "windows" and key not in keys:
                    continue
                if len(windows) == MAX_WINDOWS:
                    truncated = True
                    break
                layers = []
                for index, layer in enumerate(islice(page, MAX_LAYERS + 1), 1):
                    if index > MAX_LAYERS:
                        truncated = True
                        break
                    layer_key = f"{key}:{index}"
                    entry = {"key": layer_key, "name": layer.name}
                    if kind == "graph":
                        plots = layer.plot_list()
                        truncated |= len(plots) > MAX_OBJECTS
                        entry["plots"] = [
                            self.plot_fingerprint(plot, f"{layer_key}:{i}")
                            for i, plot in enumerate(plots[:MAX_OBJECTS], 1)
                        ]
                    else:
                        entry["rows"], entry["cols"] = layer.shape
                        if kind == "wks":
                            entry["allocated_rows"] = entry["rows"]
                            entry["rows"] = layer.rows
                        if kind == "mat":
                            count = layer.depth
                            truncated |= count > MAX_OBJECTS
                            entry["objects"] = [{"key": f"{layer_key}:{i}"} for i in range(1, min(count, MAX_OBJECTS) + 1)]
                    layers.append(entry)
                windows.append({
                    "key": key, "kind": kind, "short_name": page.name,
                    "long_name": page.lname, "layers": layers,
                })
        return {
            "project_id": self.project_id,
            "windows": sorted(windows, key=lambda window: window["key"]),
            "truncated": truncated,
        }

    @staticmethod
    def plot_fingerprint(plot, key):
        entry = {"key": key, "name": plot.name}
        try:
            entry["style"] = f"{plot.color!s}/{plot.symbol_size:.4g}"
        except (AttributeError, RuntimeError, TypeError, ValueError):
            pass
        return entry
