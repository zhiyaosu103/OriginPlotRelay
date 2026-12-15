package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"

	"origin-mcp/pkg/bridge"
	"origin-mcp/pkg/catalog"
	"origin-mcp/pkg/csvprep"
)

const (
	maxInputBytes  = csvprep.MaxBytes
	maxCells       = 4096
	maxMatrixRows  = 4096
	maxMatrixCols  = 256
	maxExportWidth = 2400
)

type Error struct {
	Code        string   `json:"code"`
	Message     string   `json:"message"`
	Recoverable bool     `json:"recoverable"`
	NextActions []string `json:"next_actions"`
	Contract    string   `json:"contract,omitempty"`
	StepIndex   *int     `json:"step_index,omitempty"`
	Diff        any      `json:"diff,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func Reject(code, message, contract string, recoverable bool, actions ...string) *Error {
	return &Error{Code: code, Message: message, Recoverable: recoverable, NextActions: actions, Contract: contract}
}

type Bridge interface {
	Status() (bridge.LeaseInfo, error)
	CallInSession(context.Context, bridge.LeaseInfo, string, any, any) error
}

type Action struct {
	Contract  string           `json:"contract" jsonschema:"Exact origin://contracts URI."`
	Arguments map[string]any   `json:"arguments" jsonschema:"Input object described by the contract."`
	CSV       *csvprep.Options `json:"csv_options,omitempty" jsonschema:"Optional source encoding and metadata controls for the CSV import contract."`
}

type Upstream struct {
	Method string         `json:"method"`
	Kwargs map[string]any `json:"kwargs"`
}

type route struct {
	tool   string
	method string
}

const (
	PlotContract        = "origin://contracts/plot/plot_from_range"
	ScriptContract      = "origin://contracts/core/run_labtalk"
	CSVContract         = "origin://contracts/data/import_csv"
	ExcelContract       = "origin://contracts/data/import_excel"
	CloneContract       = "origin://contracts/data/clone_import"
	NativeCSVMethod     = "import_prepared_csv"
	NativeExcelMethod   = "import_native_excel"
	GuardedExportMethod = "guarded_export_png"
	GuardedFitMethod    = "guarded_nonlinear_fit"
	GuardedPeaksMethod  = "guarded_peak_find"
	NativeLinearMethod  = "native_linear_fit"
	NativeScalarMethod  = "native_scalar_query"
	NativePlotMethod    = "native_plot_range"
	NativeCloneMethod   = "native_clone_csv"
)

var routes = map[string]route{
	CSVContract:                           {"import_ref", NativeCSVMethod},
	ExcelContract:                         {"import_ref", NativeExcelMethod},
	CloneContract:                         {"import_ref", NativeCloneMethod},
	"origin://contracts/data/filter_rows": {"transform_ref", "filter_rows"},
	"origin://contracts/data/write_worksheet":  {"transform_ref", "write_worksheet"},
	"origin://contracts/data/create_matrix":    {"matrix_io", "create_matrix"},
	"origin://contracts/data/read_matrix":      {"matrix_io", "read_matrix"},
	"origin://contracts/data/write_matrix":     {"matrix_io", "write_matrix"},
	"origin://contracts/data/transform_matrix": {"matrix_io", "transform_matrix"},
	PlotContract:                               {"plot_quick", "plot_range"},
	"origin://contracts/plot/export_graph":     {"export_figure", GuardedExportMethod},
	"origin://contracts/analysis/run_analysis": {"run_analysis", "run_analysis"},
	ScriptContract:                             {"run_script", "run_labtalk"},
}

// RouteTool reports registration only. Prepare still validates every argument.
func RouteTool(uri string) string { return routes[uri].tool }

type Gate struct {
	contracts map[string]*jsonschema.Resolved
	roots     []string
	bridge    Bridge
}

func New(ctx context.Context, db *catalog.Catalog, bridge Bridge, rawRoots string) (*Gate, error) {
	g := &Gate{contracts: make(map[string]*jsonschema.Resolved, len(routes)), bridge: bridge}
	for uri := range routes {
		item, err := db.Read(ctx, uri)
		if err != nil {
			return nil, fmt.Errorf("load gate contract %s: %w", uri, err)
		}
		var doc struct {
			Schema *jsonschema.Schema `json:"input_schema"`
		}
		if err := json.Unmarshal(item.Body, &doc); err != nil || doc.Schema == nil {
			return nil, fmt.Errorf("invalid gate contract %s", uri)
		}
		resolved, err := doc.Schema.Resolve(nil)
		if err != nil {
			return nil, fmt.Errorf("resolve gate contract %s: %w", uri, err)
		}
		g.contracts[uri] = resolved
	}
	return g.WithRoots(filepath.SplitList(rawRoots))
}

func (base *Gate) WithRoots(dirs []string) (*Gate, error) {
	g := &Gate{contracts: base.contracts, bridge: base.bridge}
	for _, dir := range dirs {
		root, err := canonicalExisting(dir)
		if err != nil {
			return nil, fmt.Errorf("invalid allowed root %q: %w", dir, err)
		}
		stat, err := os.Stat(root)
		if err != nil || !stat.IsDir() || filepath.Dir(root) == root {
			return nil, fmt.Errorf("allowed root is not a directory: %s", dir)
		}
		g.roots = append(g.roots, root)
	}
	return g, nil
}

func (g *Gate) Prepare(action Action, tool string) (Upstream, error) {
	r, ok := routes[action.Contract]
	if !ok || tool != "" && r.tool != tool {
		return Upstream{}, Reject("unsupported_action", "This contract is not executable by this tool.", action.Contract, false,
			"read the contract or use an action supported by the scene tool")
	}
	resolved := g.contracts[action.Contract]
	for key := range action.Arguments {
		if _, ok := resolved.Schema().Properties[key]; !ok {
			return Upstream{}, contractError(action.Contract, "an argument is not declared by the contract")
		}
	}
	if action.Arguments == nil {
		return Upstream{}, contractError(action.Contract, "arguments must be an object")
	}
	if err := resolved.Validate(action.Arguments); err != nil {
		return Upstream{}, contractError(action.Contract, err.Error())
	}
	if err := checkInput(action.Arguments, 0); err != nil {
		return Upstream{}, withContract(err, action.Contract)
	}
	if action.CSV != nil {
		if r.method != NativeCSVMethod {
			return Upstream{}, contractError(action.Contract, "csv_options applies only to CSV import")
		}
		if err := action.CSV.Validate(); err != nil {
			return Upstream{}, contractError(action.Contract, err.Error())
		}
	}
	args := make(map[string]any, len(action.Arguments))
	for name, value := range action.Arguments {
		args[name] = value
	}
	if err := g.checkRoute(r.method, args); err != nil {
		return Upstream{}, withContract(err, action.Contract)
	}
	if r.method == "run_analysis" {
		switch args["analysis"] {
		case "linear_fit":
			return Upstream{NativeLinearMethod, args}, nil
		case "nonlinear_fit":
			options := args["options"].(map[string]any)
			if options["function"] == "ShirleyVoigt" {
				return Upstream{GuardedFitMethod, map[string]any{"worksheet": args["worksheet"], "x_col": args["x_col"], "y_col": args["y_col"], "function": options["function"], "eta": options["eta"], "groups": options["groups"]}}, nil
			}
			return Upstream{GuardedFitMethod, map[string]any{
				"worksheet": args["worksheet"], "x_col": args["x_col"], "y_col": args["y_col"], "function": options["function"],
			}}, nil
		case "peak_find":
			return Upstream{GuardedPeaksMethod, args}, nil
		}
	}
	switch r.method {
	case "plot_range":
		return Upstream{NativePlotMethod, args}, nil
	case "run_labtalk":
		return Upstream{NativeScalarMethod, args}, nil
	}
	return Upstream{r.method, args}, nil
}

func (u Upstream) RequiredCapability() []string {
	if u.Method == GuardedFitMethod && u.Kwargs["function"] == "ShirleyVoigt" {
		return []string{u.Method, "shirley_voigt_v1"}
	}
	switch u.Method {
	case GuardedExportMethod, GuardedFitMethod, GuardedPeaksMethod, NativeCSVMethod, NativeExcelMethod,
		NativeLinearMethod, NativeScalarMethod, NativePlotMethod, NativeCloneMethod:
		return []string{u.Method}
	default:
		return nil
	}
}

func withContract(err error, uri string) error {
	var rejected *Error
	if errors.As(err, &rejected) {
		rejected.Contract = uri
	}
	return err
}

func contractError(uri, message string) *Error {
	return Reject("contract_invalid", message, uri, false, "read the contract and correct the arguments")
}

func (g *Gate) Ready(ctx context.Context, required ...string) (bridge.LeaseInfo, error) {
	return g.ready(ctx, nil, required...)
}

func (g *Gate) RootCount() int { return len(g.roots) }

func (g *Gate) Health(ctx context.Context) (bridge.LeaseInfo, []string, error) {
	var caps []string
	lease, err := g.ready(ctx, &caps)
	return lease, caps, err
}

func (g *Gate) ready(ctx context.Context, caps *[]string, required ...string) (bridge.LeaseInfo, error) {
	lease, err := g.bridge.Status()
	if err != nil {
		return lease, BridgeError(err, false)
	}
	age := time.Since(lease.UpdatedAt)
	if age > 25*time.Second || age < -5*time.Second || !time.Now().Before(lease.ExpiresAt) {
		return lease, Reject("lease_expired", "Origin Bridge heartbeat is stale or invalid.", "", true,
			"wait for Origin to resume and run origin-mcp doctor")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var ping struct {
		OriginPID    int      `json:"origin_pid"`
		Capabilities []string `json:"capabilities"`
	}
	if err := g.bridge.CallInSession(ctx, lease, "ping", nil, &ping); err != nil {
		return lease, BridgeError(err, false)
	}
	if ping.OriginPID != lease.OriginPID {
		return lease, Reject("generation_mismatch", "The Bridge PID did not match its lease.", "", true, "refresh Origin status")
	}
	if caps != nil {
		*caps = ping.Capabilities
	}
	for _, capability := range required {
		if !slices.Contains(ping.Capabilities, capability) {
			return lease, Reject("bridge_update_required", "The running Origin Bridge lacks "+capability+".", "", true,
				"restart Origin with the current startup hook")
		}
	}
	return lease, nil
}

func BridgeError(err error, sentAction bool) error {
	var remote *bridge.Error
	if errors.As(err, &remote) && (sentAction || remote.Code != "outcome_unknown") {
		actions := remote.NextActions
		if len(actions) == 0 {
			actions = []string{"inspect Origin state before retrying"}
		}
		return Reject(remote.Code, remote.Message, "", remote.Recoverable, actions...)
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return Reject("bridge_unavailable", "No Origin Bridge lease was found.", "", true, "open OriginPro and check the OriginPlotRelay startup log")
	case errors.Is(err, context.Canceled):
		return Reject("request_cancelled", "The request was cancelled.", "", true, "inspect Origin state before retrying")
	default:
		return Reject("bridge_unavailable", "Origin Bridge did not respond to the request.", "", true,
			"check Origin responsiveness", "verify the Bridge heartbeat")
	}
}

func canonicalExisting(path string) (string, error) {
	if err := localAbsolute(path); err != nil {
		return "", err
	}
	path, err := resolveExisting(path)
	if err != nil {
		return "", err
	}
	if err := localAbsolute(path); err != nil {
		return "", err
	}
	return path, nil
}

func localAbsolute(path string) error {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, "//") {
		return fmt.Errorf("expected an absolute local path")
	}
	volume := filepath.VolumeName(path)
	for _, part := range strings.FieldsFunc(path[len(volume):], func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == "." || part == ".." || strings.TrimRight(part, " .") != part ||
			strings.ContainsAny(part, ":<>|\"?*\x00\r\n\t;%$") || reservedDevice(part) {
			return fmt.Errorf("ambiguous or unsafe path component")
		}
	}
	return nil
}

func reservedDevice(part string) bool {
	base, _, _ := strings.Cut(strings.ToUpper(part), ".")
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
		digit, width := utf8.DecodeRuneInString(base[3:])
		return width == len(base)-3 && strings.ContainsRune("123456789¹²³", digit)
	}
	return false
}

func (g *Gate) File(path string, output, overwrite bool) (string, error) {
	denied := func() error {
		return Reject("path_denied", "Path must resolve within the workspace confirmed for this session.", "", false,
			"use the confirmed directory or start a new MCP session to change it")
	}
	if len(g.roots) == 0 || localAbsolute(path) != nil {
		return "", denied()
	}
	resolved, err := canonicalExisting(path)
	if output && errors.Is(err, os.ErrNotExist) {
		if _, linkErr := os.Lstat(path); !errors.Is(linkErr, os.ErrNotExist) {
			return "", denied()
		}
		parent, parentErr := canonicalExisting(filepath.Dir(path))
		if parentErr == nil {
			resolved, err = filepath.Join(parent, filepath.Base(path)), nil
		}
	}
	if err != nil {
		return "", denied()
	}
	allowed := false
	for _, root := range g.roots {
		rel, relErr := filepath.Rel(root, resolved)
		if relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", denied()
	}
	stat, err := os.Stat(resolved)
	switch {
	case output && errors.Is(err, os.ErrNotExist):
		return resolved, nil
	case err != nil || !stat.Mode().IsRegular():
		return "", denied()
	case output && !overwrite:
		return "", Reject("overwrite_required", "The target already exists and overwrite is false.", "", false,
			"choose a new filename or explicitly allow overwrite")
	case !output && stat.Size() > maxInputBytes:
		return "", tooLarge("File exceeds the synchronous 16 MiB limit.")
	default:
		return resolved, nil
	}
}
