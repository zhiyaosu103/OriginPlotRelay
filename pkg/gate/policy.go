package gate

import (
	"math"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

var (
	stepReference  = regexp.MustCompile(`^\$[a-zA-Z0-9_-]+\.`)
	worksheetRange = regexp.MustCompile(`^\[[A-Za-z0-9_]+\][A-Za-z0-9_]+!?\([A-Za-z0-9]+,[A-Za-z0-9]+\)$`)
	objectName     = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	worksheetName  = regexp.MustCompile(`^(\[[A-Za-z0-9_]+\])?[A-Za-z0-9_]+$`)
	safeScript     = regexp.MustCompile(`(?i)^\s*type\s+(@V|@X|[+-]?[0-9]+(?:\.[0-9]+)?)\s*;?\s*$`)
)

func tooLarge(message string) *Error {
	return Reject("size_limit", message, "", false, "narrow the range or split the input into smaller requests")
}

func scriptRisk(message string) *Error {
	return Reject("script_risk", message, "", false, "use the typed noninteractive scene tool")
}

func checkInput(value any, depth int) error {
	if depth > 8 {
		return tooLarge("Arguments are nested too deeply.")
	}
	switch value := value.(type) {
	case map[string]any:
		if len(value) > 64 {
			return tooLarge("Too many object fields.")
		}
		for key, item := range value {
			if key == "__origin_mcp_type__" || key == "__origin_mcp_path__" {
				return scriptRisk("Wire type markers cannot be supplied by an MCP caller.")
			}
			if err := checkInput(item, depth+1); err != nil {
				return err
			}
		}
	case []any:
		if len(value) > maxMatrixRows {
			return tooLarge("An inline array exceeds the synchronous size limit.")
		}
		for _, item := range value {
			if err := checkInput(item, depth+1); err != nil {
				return err
			}
		}
	case string:
		if len(value) > 4096 {
			return tooLarge("An inline string exceeds 4096 bytes.")
		}
		if stepReference.MatchString(value) || strings.ContainsRune(value, 0) {
			return scriptRisk("Dynamic step references and NUL are unavailable in M3.")
		}
	}
	return nil
}

func (g *Gate) checkRoute(method string, args map[string]any) error {
	if method != "run_labtalk" {
		for key, value := range args {
			literal := key == "path" || method == NativeExcelMethod && key == "excel_sheet"
			if text, ok := value.(string); ok && !literal && strings.ContainsAny(text, ";\r\n\"%$") {
				return scriptRisk("Use literal values without LabTalk statement or substitution markers.")
			}
		}
	}
	switch method {
	case NativeCSVMethod:
		path, err := g.File(args["path"].(string), false, false)
		if err != nil {
			return err
		}
		if strings.ToLower(filepath.Ext(path)) != ".csv" {
			return contractError("", "the CSV contract requires a .csv file")
		}
		args["path"] = path
	case NativeExcelMethod:
		return g.checkExcel(args)
	case NativeCloneMethod:
		book, ok := args["book_name"].(string)
		files, list := args["files"].([]any)
		if !ok || !objectName.MatchString(book) || !list || len(files) < 1 || len(files) > 4 {
			return contractError("", "clone import requires a workbook short name and 1–4 local CSV files")
		}
		paths := make([]string, len(files))
		for i, item := range files {
			path, err := g.File(item.(string), false, false)
			if err != nil {
				return err
			}
			if !strings.EqualFold(filepath.Ext(path), ".csv") {
				return contractError("", "the verified clone import path requires CSV sources")
			}
			paths[i] = path
		}
		args["files"] = paths
	case "filter_rows":
		conditions := args["conditions"].([]any)
		if len(conditions) < 1 || len(conditions) > 32 {
			return tooLarge("Supply 1 to 32 structured filter conditions.")
		}
		for _, value := range conditions {
			condition := value.(map[string]any)
			for key := range condition {
				if key != "column" && key != "op" && key != "value" {
					return contractError("", "a filter condition has an unknown field")
				}
			}
			if !validColumn(condition["column"]) || !oneOf(condition["op"], "eq", "ne", "gt", "ge", "lt", "le") || !scalar(condition["value"]) {
				return contractError("", "use a column, a scalar value and an operator eq/ne/gt/ge/lt/le")
			}
		}
		if args["combine"] != nil && !oneOf(args["combine"], "and", "or") {
			return contractError("", "combine must be and or or")
		}
	case "write_worksheet":
		rows := args["rows"].([]any)
		if err := checkRows(rows, true); err != nil {
			return err
		}
		width := len(rows[0].([]any))
		if labels, ok := args["columns"].([]any); ok && len(labels) != width {
			return contractError("", "column labels must match the width of the rows")
		}
		if start, ok := number(args["start_col"]); ok {
			if start < 0 {
				return contractError("", "use a valid start column")
			}
			if start+float64(width) > maxMatrixCols {
				return tooLarge("The worksheet write extends beyond 256 columns.")
			}
		}
	case "create_matrix", "write_matrix", "read_matrix", "transform_matrix":
		return checkMatrix(method, args)
	case "plot_range":
		if !worksheetRange.MatchString(args["data_range"].(string)) {
			return scriptRisk("Use an explicit X,Y worksheet range such as [Book1]Sheet1!(1,2).")
		}
		if args["export_path"] != nil {
			return scriptRisk("Export is a separate explicit action with an overwrite policy.")
		}
		if args["plot_type"] != nil && !oneOf(args["plot_type"], "?", "line", "scatter", "line_symbol", "column") ||
			args["template"] != nil && !oneOf(args["template"], "line", "scatter", "line_symbol", "column") {
			return contractError("", "use a built-in line, scatter, line_symbol or column plot")
		}
	case GuardedExportMethod:
		overwrite, ok := args["overwrite"].(bool)
		if !ok {
			return scriptRisk("Export requires an explicit overwrite flag.")
		}
		width, ok := number(args["width"])
		if !ok || width < 1 || width > maxExportWidth {
			return tooLarge("Specify a raster export width of 1 to 2400 pixels.")
		}
		if name, ok := args["graph_name"].(string); !ok || !objectName.MatchString(name) {
			return contractError("", "export requires an explicit graph short name")
		}
		path, err := g.File(args["path"].(string), true, overwrite)
		if err != nil {
			return err
		}
		if !strings.EqualFold(filepath.Ext(path), ".png") {
			return contractError("", "the guarded export uses PNG")
		}
		args["path"] = path
	case "run_analysis":
		if args["include_output"] == true {
			return tooLarge("Read generated results through a reference instead of inlining rows.")
		}
		if args["output_sheet"] != nil {
			name, _ := args["output_sheet"].(string)
			if args["analysis"] != "peak_find" || len(name) > 28 || !objectName.MatchString(name) {
				return scriptRisk("Only peak_find accepts an explicit output book short name.")
			}
		}
		name, ok := args["worksheet"].(string)
		if !ok || !worksheetName.MatchString(name) || !validColumn(args["y_col"]) ||
			args["x_col"] != nil && !validColumn(args["x_col"]) {
			return contractError("", "use an explicit worksheet and a valid column identifier")
		}
		options, _ := args["options"].(map[string]any)
		if args["analysis"] == "nonlinear_fit" {
			if options["function"] == "ShirleyVoigt" {
				groups, _ := options["groups"].([]any)
				eta, ok := options["eta"].(float64)
				if !validColumn(args["x_col"]) || len(options) != 3 || !ok || !(eta >= 0 && eta <= 1) || len(groups) < 1 || len(groups) > 6 {
					return scriptRisk("Expected 1-6 peak groups and eta between 0 and 1.")
				}
				for _, item := range groups {
					fields, _ := item.([]any)
					if len(fields) != 4 {
						return scriptRisk("Expected center, FWHM, shift and relative height.")
					}
					for j, v := range fields {
						x, ok := v.(float64)
						if !ok || !(math.Abs(x) <= 1e6) || j == 1 && x <= 0 || j == 3 && x < 0 {
							return scriptRisk("Invalid peak parameters.")
						}
					}
				}
				return nil
			}
			if !validColumn(args["x_col"]) || len(options) != 1 || !oneOf(options["function"], "ExpDec1", "Gauss", "Lorentz") {
				return scriptRisk("Nonlinear fitting requires X, Y and an approved function (ExpDec1, Gauss or Lorentz).")
			}
		} else if len(options) != 0 {
			return scriptRisk("Free-form X-Function options are unavailable on this route.")
		}
	case "run_labtalk":
		if !safeScript.MatchString(args["script"].(string)) {
			return scriptRisk("Only noninteractive scalar type queries are admitted by run_script.")
		}
	}
	return nil
}

func checkMatrix(method string, args map[string]any) error {
	switch method {
	case "transform_matrix":
		if !oneOf(args["operation"], "transpose", "rotate_90", "flip_horizontal", "flip_vertical") {
			return contractError("", "unsupported matrix transformation")
		}
		return nil
	case "read_matrix":
		for _, name := range []string{"object_index", "start_row", "start_col"} {
			if value, ok := number(args[name]); ok && value < 0 {
				return contractError("", "matrix object indexes and offsets must be nonnegative")
			}
		}
		for key, fallback := range map[string]int{"max_rows": 32, "max_cols": 32} {
			if args[key] == nil {
				args[key] = fallback
			}
		}
		return checkDimensions(args["max_rows"], args["max_cols"])
	default:
		if args["formula"] != nil || args["dstack"] == true {
			return scriptRisk("Matrix formulas and 3D stacks are unavailable in the M3 matrix route.")
		}
		if index, ok := number(args["object_index"]); ok && index < 0 {
			return contractError("", "matrix object indexes must be nonnegative")
		}
		for _, name := range []string{"fill_value", "missing_value"} {
			if value := args[name]; value != nil && !scalar(value) {
				return contractError("", "matrix fill and missing values must be bounded numbers")
			}
		}
		if xy, ok := args["xymap"].([]any); ok {
			x1, _ := number(xy[0])
			x2, _ := number(xy[1])
			y1, _ := number(xy[2])
			y2, _ := number(xy[3])
			if !(x1 < x2 && y1 < y2) || math.Abs(x1) > 1e100 || math.Abs(x2) > 1e100 ||
				math.Abs(y1) > 1e100 || math.Abs(y2) > 1e100 {
				return contractError("", "matrix XY limits must be ordered bounded numbers")
			}
		}
		if rows, ok := args["data"].([]any); ok {
			return checkRows(rows, false)
		}
		if args["rows"] == nil {
			args["rows"] = 10
		}
		if args["cols"] == nil {
			args["cols"] = 10
		}
		return checkDimensions(args["rows"], args["cols"])
	}
}

func checkDimensions(row, col any) error {
	rows, rowOK := number(row)
	cols, colOK := number(col)
	if !rowOK || !colOK || rows < 1 || cols < 1 || rows > maxMatrixRows || cols > maxMatrixCols || rows*cols > maxCells {
		return tooLarge("Inline matrix data is limited to 4096 cells and 256 columns.")
	}
	return nil
}

func checkRows(rows []any, allowText bool) error {
	if len(rows) == 0 {
		return contractError("", "provide at least one row")
	}
	first, ok := rows[0].([]any)
	if !ok {
		return contractError("", "provide rectangular array rows")
	}
	if err := checkDimensions(len(rows), len(first)); err != nil {
		return err
	}
	for _, item := range rows {
		row, ok := item.([]any)
		if !ok || len(row) != len(first) {
			return contractError("", "row width must be consistent")
		}
		for _, cell := range row {
			n, numeric := number(cell)
			if numeric && math.Abs(n) <= 1e100 || allowText && scalar(cell) {
				continue
			}
			return contractError("", "cell values must be bounded scalars")
		}
	}
	return nil
}

func number(value any) (float64, bool) {
	switch x := value.(type) {
	case float64:
		return x, !math.IsInf(x, 0) && !math.IsNaN(x)
	case int:
		return float64(x), true
	default:
		return 0, false
	}
}

func scalar(value any) bool {
	if n, ok := number(value); ok {
		return math.Abs(n) <= 1e100
	}
	switch value := value.(type) {
	case nil, bool:
		return true
	case string:
		return len(value) <= 256 && !strings.HasPrefix(value, "=") && strings.IndexFunc(value, unicode.IsControl) < 0
	default:
		return false
	}
}

func validColumn(value any) bool {
	if n, ok := number(value); ok {
		return n >= 0 && n < 256 && n == math.Trunc(n)
	}
	s, ok := value.(string)
	return ok && len(s) <= 32 && objectName.MatchString(s)
}

func oneOf(value any, choices ...string) bool {
	s, ok := value.(string)
	for _, choice := range choices {
		if ok && s == choice {
			return true
		}
	}
	return false
}
