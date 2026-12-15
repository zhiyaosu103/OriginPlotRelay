package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"origin-mcp/pkg/bridge"
	"origin-mcp/pkg/catalog"
	"origin-mcp/pkg/catalogmcp"
	"origin-mcp/pkg/compiler"
	"origin-mcp/pkg/csvprep"
	"origin-mcp/pkg/diff"
	"origin-mcp/pkg/gate"
	"origin-mcp/pkg/state"
)

const Version = "11.0.0"

type Health struct {
	Service string `json:"service"`
	Version string `json:"version"`
	Roots   int    `json:"allowed_root_count"`
}

var scenes = []string{"core", "data", "plot", "analysis"}

type Daemon struct {
	db      *catalog.Catalog
	gate    *gate.Gate
	bridge  gate.Bridge
	state   stateStore
	refs    state.Registry
	origin  chan struct{}
	confirm func(string) bool
}

func New(ctx context.Context, db *catalog.Catalog, backend gate.Bridge, roots string) (*Daemon, error) {
	preflight, err := gate.New(ctx, db, backend, roots)
	if err != nil {
		return nil, err
	}
	return &Daemon{confirm: confirmLocal, db: db, gate: preflight, bridge: backend, state: stateStore{items: make(map[string]stateEntry)},
		origin: make(chan struct{}, 1)}, nil
}

func ValidScene(scene string) bool { return slices.Contains(scenes, scene) }

func (d *Daemon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(Health{"OriginPlotRelay", Version, d.gate.RootCount()})
	})
	for _, scene := range scenes {
		server := sync.OnceValue(func() *mcp.Server { return d.sceneServer(scene) })
		mux.Handle("/mcp/"+scene, mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server() },
			&mcp.StreamableHTTPOptions{JSONResponse: true, SessionTimeout: 10 * time.Minute, MaxRequestBodyBytes: 1 << 20}))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if host != "127.0.0.1" && !strings.EqualFold(host, "localhost") {
			http.Error(w, "invalid loopback Host", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, "http://"+r.Host) {
			http.Error(w, "invalid Origin header", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (d *Daemon) sceneServer(scene string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "origin-mcp-" + scene, Version: Version}, &mcp.ServerOptions{
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}, Resources: &mcp.ResourceCapabilities{}},
		Instructions: "CSV XY: run_batch.quick directly. Advanced figure or workflow: read origin://contracts/plot/figure_spec or origin://contracts/core/workflow_spec once.",
	})
	listed := []mcp.Resource{
		{URI: "origin://docs/2027/native/baseline", Name: "OriginPro 2027 runtime baseline", MIMEType: "text/markdown"},
		{URI: "origin://styles/2027/global", Name: "Graph-page style evidence", MIMEType: "application/json"},
	}
	catalogmcp.RegisterListed(server, d.db, d.readResource, listed)
	d.addSpecResources(server)
	register(server, "inspect_state", "Check Bridge health or obtain a session snapshot URI.", true, d.inspectState)
	d.registerBatch(server)
	d.newVisualTool(server)
	switch scene {
	case "data":
		d.actionTool(server, "import_ref", "Import a local CSV or Excel worksheet, or clone a workbook from local CSV files.")
		d.actionTool(server, "transform_ref", "Filter or write a bounded worksheet.")
		d.actionTool(server, "matrix_io", "Create, read, write or transform a bounded matrix.")
	case "plot":
		register(server, "compile_figure", "Compile a declarative figure to a dry-run workflow.", true, d.compileFigure)
		d.actionTool(server, "plot_quick", "Plot a bounded worksheet XY range using a built-in template.")
		register(server, "export_figure", "Export paths in one call. PNG/SVG need graph_name. OPJU saves a complete project copy.", false, d.exportFigure)
	case "analysis":
		d.actionTool(server, "run_analysis", "Run bounded analysis. nonlinear_fit accepts ShirleyVoigt options with eta [0,1] and 1-6 groups [center,FWHM,satellite shift,relative height], zero height for singlets. X must increase.")
		d.actionTool(server, "run_script", "Run a safe noninteractive LabTalk scalar query.")
		register(server, "manage_task", "Submit, check or cancel a guarded session task.", false, d.manageTask)
	}
	return server
}

type handler[In any] func(context.Context, *mcp.ServerSession, In) (map[string]any, error)

func register[In any](server *mcp.Server, name, description string, readonly bool, invoke handler[In]) {
	mcp.AddTool(server, &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readonly}},
		func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
			result, err := invoke(ctx, req.Session, in)
			if err != nil {
				return toolError(err)
			}
			return nil, result, nil
		})
}

func toolError(err error) (*mcp.CallToolResult, any, error) {
	var rejected *gate.Error
	if !errors.As(err, &rejected) {
		return nil, nil, err
	}
	body, marshalErr := json.Marshal(map[string]any{"error": rejected})
	if marshalErr != nil {
		return nil, nil, marshalErr
	}
	return &mcp.CallToolResult{IsError: true, StructuredContent: json.RawMessage(body),
		Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, nil, nil
}

func (d *Daemon) actionTool(server *mcp.Server, name, description string) {
	register(server, name, description, false,
		func(ctx context.Context, session *mcp.ServerSession, in gate.Action) (map[string]any, error) {
			release, err := d.acquire(ctx)
			if err != nil {
				return nil, err
			}
			defer release()
			prepared, err := d.gate.Prepare(in, name)
			if err != nil {
				return nil, err
			}
			var files csvFiles
			defer files.close()
			summary, err := files.prepareAction(ctx, &prepared, in.CSV, false)
			if err != nil {
				return nil, err
			}
			lease, err := d.gate.Ready(ctx, prepared.RequiredCapability()...)
			if err != nil {
				return nil, err
			}
			writes := prepared.Method != "read_matrix" && prepared.Method != gate.NativeScalarMethod
			var before diff.Snapshot
			if writes {
				before = d.observe(ctx, lease)
			}
			var raw json.RawMessage
			callErr := d.bridge.CallInSession(ctx, lease, "call_client", prepared, &raw)
			var changes diff.Summary
			if writes {
				changes = diff.Between(before, d.observe(ctx, lease)).Summary()
			}
			if callErr != nil {
				err := gate.BridgeError(callErr, true)
				var blocked *gate.Error
				if writes && errors.As(err, &blocked) {
					blocked.Diff = changes
				}
				return nil, err
			}
			reply := d.saveResult(session, raw)
			if summary != nil {
				reply["csv_summary"] = summary
			}
			if writes {
				reply["diff"] = changes
			}
			switch prepared.Method {
			case gate.NativeExcelMethod, "filter_rows", "write_worksheet":
				ref, err := d.issueActionWorksheetRef(session, lease, raw)
				if err != nil {
					return nil, err
				}
				reply["ref"] = ref
			case gate.NativeCloneMethod:
				refs, err := d.issueCloneRefs(session, lease, raw)
				if err != nil {
					return nil, err
				}
				reply["refs"] = refs
			}
			return reply, nil
		})
}

func (d *Daemon) acquire(ctx context.Context) (func(), error) {
	select {
	case d.origin <- struct{}{}:
		return func() { <-d.origin }, nil
	case <-ctx.Done():
		return nil, gate.Reject("request_cancelled", "The queued request was cancelled.", "", true, "retry when ready")
	}
}

func (d *Daemon) saveResult(session *mcp.ServerSession, raw json.RawMessage) map[string]any {
	handle := d.state.put(stateEntry{owner: session, data: raw})
	return map[string]any{"uri": "origin://state/" + handle}
}

type inspectInput struct {
	Capability string   `json:"capability,omitempty" jsonschema:"Health only: check one capability."`
	Scope      string   `json:"scope,omitempty" jsonschema:"health, project, windows, file, reference or slice."`
	WindowKeys []string `json:"window_keys,omitempty"`
	Path       string   `json:"path,omitempty"`
	Ref        string   `json:"ref,omitempty"`
	Row        int      `json:"row,omitempty"`
	Col        int      `json:"col,omitempty"`
	Rows       int      `json:"rows,omitempty"`
	Cols       int      `json:"cols,omitempty"`
}

func (d *Daemon) inspectState(ctx context.Context, session *mcp.ServerSession, in inspectInput) (map[string]any, error) {
	if in.Capability != "" && (len(in.Capability) > 128 || (in.Scope != "" && in.Scope != "health")) {
		return nil, gate.Reject("contract_invalid", "Use capability only for health (max 128 bytes).", "", false, "omit capability or select health")
	}
	if in.Scope == "file" || in.Scope == "reference" || in.Scope == "slice" {
		return d.inspectReference(ctx, session, in)
	}
	if in.Path != "" || in.Ref != "" || in.Row != 0 || in.Col != 0 || in.Rows != 0 || in.Cols != 0 {
		return nil, gate.Reject("contract_invalid", "Reference fields require file, reference or slice scope.", "", false, "correct the requested scope")
	}
	switch in.Scope {
	case "", "health":
		if len(in.WindowKeys) != 0 {
			return nil, gate.Reject("contract_invalid", "Window keys require windows scope.", "", false, "use scope windows")
		}
		lease, caps, err := d.gate.Health(ctx)
		if err != nil {
			return nil, err
		}
		if in.Capability != "" {
			if slices.Contains(caps, in.Capability) {
				caps = []string{in.Capability}
			} else {
				caps = []string{}
			}
		}
		return map[string]any{"status": "ready", "capabilities": caps, "origin_pid": lease.OriginPID, "generation": lease.Generation}, nil
	case "windows":
		if len(in.WindowKeys) == 0 || len(in.WindowKeys) > 32 {
			return nil, gate.Reject("size_limit", "Supply 1 to 32 window keys.", "", false, "narrow the window selection")
		}
		for _, key := range in.WindowKeys {
			if len(key) == 0 || len(key) > 128 {
				return nil, gate.Reject("contract_invalid", "A window key is invalid.", "", false, "use a window key from a project snapshot")
			}
		}
	case "project":
		if len(in.WindowKeys) != 0 {
			return nil, gate.Reject("contract_invalid", "Window keys require windows scope.", "", false, "use scope windows")
		}
	default:
		return nil, gate.Reject("contract_invalid", "Unknown inspection scope.", "", false, "use health, project or windows")
	}
	lease, err := d.gate.Ready(ctx)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	if err := d.bridge.CallInSession(ctx, lease, "state_snapshot", in, &raw); err != nil {
		return nil, gate.BridgeError(err, true)
	}
	var preview struct {
		Project string `json:"project_id"`
		Windows []struct {
			Key string `json:"key"`
		} `json:"windows"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(raw, &preview); err != nil || preview.Project == "" {
		return nil, errors.New("invalid snapshot returned by Bridge")
	}
	reply := d.saveResult(session, raw)
	keys := make([]string, 0, min(len(preview.Windows), 16))
	for _, w := range preview.Windows[:cap(keys)] {
		keys = append(keys, w.Key)
	}
	reply["window_keys"] = keys
	reply["project_id"], reply["window_count"], reply["truncated"] = preview.Project, len(preview.Windows), preview.Truncated
	return reply, nil
}

type visualInput struct {
	Path    string `json:"path,omitempty" jsonschema:"Absolute raster path in an allowed root."`
	Ref     string `json:"ref,omitempty"`
	Preview bool   `json:"preview,omitempty"`
	MaxSide int    `json:"max_side,omitempty"`
	Crop    bool   `json:"crop,omitempty"`
}

type figureInput struct {
	Spec map[string]any `json:"spec" jsonschema:"See origin://contracts/plot/figure_spec for the declarative format."`
}

func (d *Daemon) compileFigure(_ context.Context, session *mcp.ServerSession, in figureInput) (map[string]any, error) {
	raw, err := json.Marshal(in.Spec)
	if err != nil {
		return nil, err
	}
	plan, err := compiler.CompileFigure(raw, d.compilePolicy(session))
	if err != nil {
		return nil, compileFailure(err, compiler.FigureURI)
	}
	reply := planned(plan)
	reply["workflow"] = plan.Figure
	return reply, nil
}

type batchStep struct {
	ID string `json:"id"`
	gate.Action
}

type batchInput struct {
	Quick    *quickInput    `json:"quick,omitempty" jsonschema:"CSV XY plot plus optional exports. No contract lookup required."`
	Native   *nativeInput   `json:"native,omitempty" jsonschema:"Use origin://contracts/core/native_review for reviewed native operations. Use dry_run first."`
	Steps    []batchStep    `json:"steps,omitempty"`
	Workflow map[string]any `json:"workflow,omitempty" jsonschema:"See origin://contracts/core/workflow_spec."`
	Figure   map[string]any `json:"figure,omitempty" jsonschema:"See origin://contracts/plot/figure_spec."`
	DryRun   bool           `json:"dry_run,omitempty"`
}

var stepID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)

func (d *Daemon) runBatch(ctx context.Context, owner *mcp.ServerSession, in batchInput) (map[string]any, error) {
	if in.Quick != nil {
		if in.Native != nil || in.Figure != nil || in.Workflow != nil || len(in.Steps) != 0 {
			return nil, gate.Reject("contract_invalid", "Use quick alone.", "", false, "omit workflow, figure, native and steps")
		}
		workflow, err := in.Quick.expand()
		if err != nil {
			return nil, err
		}
		in.Workflow = workflow
	}
	if in.Native != nil {
		if len(in.Steps) != 0 || in.Workflow != nil || in.Figure != nil {
			return nil, gate.Reject("contract_invalid", "Native requires its own request.", "", false)
		}
		return d.runNative(ctx, owner, *in.Native, in.DryRun)
	}
	if in.Workflow != nil || in.Figure != nil {
		return d.runWorkflow(ctx, owner, in)
	}
	if len(in.Steps) == 0 || len(in.Steps) > 8 {
		return nil, gate.Reject("size_limit", "Supply 1 to 8 batch steps.", "", false, "split the batch")
	}
	release, err := d.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	type preparedStep struct {
		ID     string        `json:"step_id"`
		Method string        `json:"method"`
		Params gate.Upstream `json:"params"`
	}
	steps := make([]preparedStep, 0, len(in.Steps))
	seen := make(map[string]bool)
	var capabilities []string
	for i, step := range in.Steps {
		if !stepID.MatchString(step.ID) || seen[step.ID] {
			e := gate.Reject("contract_invalid", "Step IDs must be unique alphanumeric identifiers.", step.Contract, false, "correct the step ID")
			e.StepIndex = &i
			return nil, e
		}
		seen[step.ID] = true
		action, err := d.gate.Prepare(step.Action, "")
		if err != nil {
			var e *gate.Error
			if errors.As(err, &e) {
				e.StepIndex = &i
			}
			return nil, err
		}
		steps = append(steps, preparedStep{step.ID, "call_client", action})
		for _, capability := range action.RequiredCapability() {
			if !slices.Contains(capabilities, capability) {
				capabilities = append(capabilities, capability)
			}
		}
	}
	var files csvFiles
	defer files.close()
	summaries := make(map[string]*csvprep.Summary)
	for i := range steps {
		step := &steps[i]
		summary, err := files.prepareAction(ctx, &step.Params, in.Steps[i].CSV, in.DryRun)
		if err != nil {
			var rejected *gate.Error
			if errors.As(err, &rejected) {
				rejected.StepIndex = &i
			}
			return nil, err
		}
		if summary != nil {
			summaries[step.ID] = summary
		}
	}
	if in.DryRun {
		return map[string]any{"status": "planned", "step_count": len(steps), "preflight": "static checks passed"}, nil
	}
	lease, err := d.gate.Ready(ctx, capabilities...)
	if err != nil {
		return nil, err
	}
	before := d.observe(ctx, lease)
	var raw json.RawMessage
	callErr := d.bridge.CallInSession(ctx, lease, "batch_exec", map[string]any{"steps": steps}, &raw)
	changes := diff.Between(before, d.observe(ctx, lease)).Summary()
	if callErr != nil {
		err := gate.BridgeError(callErr, true)
		var blocked *gate.Error
		if errors.As(err, &blocked) {
			blocked.Diff = changes
		}
		return nil, err
	}
	var report struct {
		Status    string `json:"status"`
		Completed []struct {
			Result json.RawMessage `json:"result"`
		} `json:"completed_steps"`
		Failed *int          `json:"failed_index"`
		Error  *bridge.Error `json:"step_error"`
	}
	if err := json.Unmarshal(raw, &report); err != nil || report.Status != "completed" && report.Status != "failed" {
		return nil, fmt.Errorf("invalid batch report")
	}
	result := d.saveResult(owner, raw)
	refs := make(map[string]string)
	cloneRefs := make(map[string][]string)
	for i, step := range steps[:min(len(report.Completed), len(steps))] {
		switch step.Params.Method {
		case gate.NativeExcelMethod, "filter_rows", "write_worksheet":
			ref, err := d.issueActionWorksheetRef(owner, lease, report.Completed[i].Result)
			if err != nil {
				return nil, err
			}
			refs[step.ID] = ref
		case gate.NativeCloneMethod:
			group, err := d.issueCloneRefs(owner, lease, report.Completed[i].Result)
			if err != nil {
				return nil, err
			}
			cloneRefs[step.ID] = group
		}
	}
	if len(refs) != 0 {
		result["refs"] = refs
	}
	if len(cloneRefs) != 0 {
		result["clone_refs"] = cloneRefs
	}
	if len(summaries) != 0 {
		completed := make(map[string]*csvprep.Summary)
		for _, step := range steps[:min(len(report.Completed), len(steps))] {
			if summary := summaries[step.ID]; summary != nil {
				completed[step.ID] = summary
			}
		}
		if len(completed) != 0 {
			result["csv_summaries"] = completed
		}
	}
	result["diff"] = changes
	result["status"], result["completed_count"] = report.Status, len(report.Completed)
	if report.Failed != nil {
		result["failed_index"], result["step_error"] = *report.Failed, report.Error
	}
	return result, nil
}

type taskInput struct {
	Operation string       `json:"operation" jsonschema:"submit, status or cancel."`
	Action    *gate.Action `json:"action,omitempty"`
	Handle    string       `json:"handle,omitempty"`
}

func (d *Daemon) manageTask(ctx context.Context, owner *mcp.ServerSession, in taskInput) (map[string]any, error) {
	switch in.Operation {
	case "submit":
		if in.Action == nil || in.Handle != "" {
			return nil, gate.Reject("contract_invalid", "Submit requires one action.", "", false, "supply a supported contract and its arguments")
		}
		release, err := d.acquire(ctx)
		if err != nil {
			return nil, err
		}
		defer release()
		action, err := d.gate.Prepare(*in.Action, "run_analysis")
		if err != nil {
			return nil, err
		}
		lease, err := d.gate.Ready(ctx, action.RequiredCapability()...)
		if err != nil {
			return nil, err
		}
		var task bridge.TaskStatus
		if err := d.bridge.CallInSession(ctx, lease, "submit_task", map[string]any{
			"method": "call_client", "params": action, "capture_state": true}, &task); err != nil {
			return nil, gate.BridgeError(err, true)
		}
		if task.ID == "" || task.State == "" {
			return nil, errors.New("invalid task receipt")
		}
		handle := d.state.put(stateEntry{owner: owner, task: task.ID, lease: lease})
		return map[string]any{"handle": handle, "state": task.State}, nil
	case "status", "cancel":
		if in.Action != nil {
			return nil, gate.Reject("contract_invalid", "Status and cancel take only a task handle.", "", false, "supply the session task handle")
		}
		entry, ok := d.state.get(owner, in.Handle)
		if !ok || entry.task == "" {
			return nil, gate.Reject("task_not_found", "Task handle was not issued to this session or has expired.", "", false, "use a current task handle")
		}
		lease, err := d.gate.Ready(ctx)
		if err != nil {
			return nil, err
		}
		if entry.lease.Generation != lease.Generation || entry.lease.LeaseID != lease.LeaseID {
			return nil, gate.Reject("generation_mismatch", "This task belongs to a previous Bridge lease.", "", false, "inspect the current Origin state")
		}
		method := "task_status"
		if in.Operation == "cancel" {
			method = "cancel_task"
		}
		var task bridge.TaskStatus
		if err := d.bridge.CallInSession(ctx, lease, method, map[string]string{"task_id": entry.task}, &task); err != nil {
			return nil, gate.BridgeError(err, true)
		}
		reply := map[string]any{"handle": in.Handle, "state": task.State}
		if task.CancelRequested {
			reply["cancel_requested"] = true
		}
		if task.Error != nil {
			reply["task_error"] = task.Error
		}
		if len(task.Result) != 0 {
			var captures struct{ Before, After diff.Snapshot }
			if json.Unmarshal(task.Result, &captures) == nil && captures.Before.Project != "" {
				reply["diff"] = diff.Between(captures.Before, captures.After).Summary()
			}
			if d.state.setTaskResult(owner, in.Handle, task.Result) {
				reply["uri"] = "origin://state/" + in.Handle
			}
		}
		return reply, nil
	default:
		return nil, gate.Reject("contract_invalid", "Unknown task operation.", "", false, "use submit, status or cancel")
	}
}
