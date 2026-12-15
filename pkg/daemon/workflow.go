package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"origin-mcp/pkg/bridge"
	"origin-mcp/pkg/catalog"
	"origin-mcp/pkg/compiler"
	"origin-mcp/pkg/csvprep"
	"origin-mcp/pkg/diff"
	"origin-mcp/pkg/gate"
	"origin-mcp/pkg/qa"
	"origin-mcp/pkg/state"
)

func (d *Daemon) compilePolicy(session *mcp.ServerSession) compiler.Policy {
	return compiler.Policy{
		CSV: func(path string) (string, error) {
			checked, err := d.gate.Prepare(gate.Action{
				Contract: gate.CSVContract, Arguments: map[string]any{"path": path},
			}, "import_ref")
			if err != nil {
				return "", err
			}
			return checked.Kwargs["path"].(string), nil
		},
		Output: func(path string, overwrite bool) (string, error) { return d.gate.File(path, true, overwrite) },
		Lookup: func(id string) (state.Reference, bool) { return d.refs.Resolve(session, id) },
	}
}

func compileFailure(err error, uri string) error {
	var validation *compiler.ValidationError
	var blocked *gate.Error
	if !errors.As(err, &blocked) {
		blocked = gate.Reject("contract_invalid", err.Error(), uri, false, "read the resource and correct the specification")
	}
	if errors.As(err, &validation) && validation.Index >= 0 {
		blocked.StepIndex = &validation.Index
	}
	if blocked.Contract == "" {
		blocked.Contract = uri
	}
	return blocked
}

func planned(plan compiler.Plan) map[string]any {
	return map[string]any{"status": "planned", "steps": plan.Steps, "preflight": "static checks passed"}
}

func (d *Daemon) registerBatch(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "run_batch", Description: "Choose quick for CSV XY and exports, figure, workflow, native or contract steps. dry_run validates without changes.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false},
	}, func(ctx context.Context, req *mcp.CallToolRequest, in batchInput) (*mcp.CallToolResult, any, error) {
		result, err := d.runBatch(ctx, req.Session, in)
		if err != nil {
			return toolError(err)
		}
		if in.DryRun || in.Workflow == nil && in.Figure == nil && in.Quick == nil {
			return nil, result, nil
		}
		fallback := map[string]any{"status": result["status"], "uri": result["uri"]}
		for _, key := range []string{"refs", "summary", "artifacts", "failed_index", "step_error", "failed_step", "warning"} {
			if value, exists := result[key]; exists {
				fallback[key] = value
			}
		}
		body, err := json.Marshal(fallback)
		if err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}}, result, nil
	})
}

func (d *Daemon) runWorkflow(ctx context.Context, owner *mcp.ServerSession, in batchInput) (map[string]any, error) {
	if len(in.Steps) != 0 || (in.Workflow == nil) == (in.Figure == nil) {
		return nil, gate.Reject("contract_invalid", "Supply one workflow or one figure.", compiler.WorkflowURI, false, "choose one input")
	}
	release, err := d.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	plan, uri, err := d.compileBatch(owner, in)
	if err != nil {
		return nil, compileFailure(err, uri)
	}
	var files csvFiles
	defer files.close()
	summaries := make(map[int]*csvprep.Summary, len(plan.CSVImports))
	for _, input := range plan.CSVImports {
		prepared, summary, err := files.prepare(ctx, input.Path, input.Options, in.DryRun)
		if err != nil {
			return nil, compileFailure(&compiler.ValidationError{Index: input.Index, Cause: err}, uri)
		}
		if !in.DryRun {
			plan.Instructions[input.Index].Params["prepared_csv"] = prepared
			summaries[input.Index] = summary
		}
	}
	if in.DryRun {
		return planned(plan), nil
	}
	capabilities := []string{compiler.Capability}
	if len(summaries) != 0 {
		capabilities = append(capabilities, gate.NativeCSVMethod)
	}
	if plan.PNG {
		capabilities = append(capabilities, gate.GuardedExportMethod)
	}
	if plan.SVG {
		capabilities = append(capabilities, "graph_export_svg")
	}
	if plan.ProjectCopy {
		capabilities = append(capabilities, "project_copy_opju")
	}
	if plan.NativeGraph {
		capabilities = append(capabilities, compiler.NativeGraphCapability)
	}
	if plan.Tracks {
		capabilities = append(capabilities, "l2_tracks_v1")
	}
	if plan.Composite {
		capabilities = append(capabilities, "l2_composite_layers")
	}
	if plan.MatrixJSON {
		capabilities = append(capabilities, compiler.MatrixJSONCapability)
	}
	lease, err := d.gate.Ready(ctx, capabilities...)
	if err != nil {
		return nil, err
	}
	for _, ref := range plan.References {
		if !currentReference(ref, lease) {
			return nil, staleReference()
		}
	}
	var result workflowResult
	err = d.bridge.CallInSession(ctx, lease, "batch_exec", map[string]any{
		"steps": plan.Instructions, "capture_state": true,
	}, &result)
	if err != nil {
		return nil, gate.BridgeError(err, true)
	}
	return d.workflowReport(owner, lease, plan, result, summaries)
}

func (d *Daemon) compileBatch(owner *mcp.ServerSession, in batchInput) (compiler.Plan, string, error) {
	policy := d.compilePolicy(owner)
	if in.Figure != nil {
		raw, err := json.Marshal(in.Figure)
		if err != nil {
			return compiler.Plan{}, compiler.FigureURI, err
		}
		plan, err := compiler.CompileFigure(raw, policy)
		return plan, compiler.FigureURI, err
	}
	raw, err := json.Marshal(in.Workflow)
	if err != nil {
		return compiler.Plan{}, compiler.WorkflowURI, err
	}
	plan, err := compiler.Compile(raw, policy)
	return plan, compiler.WorkflowURI, err
}

type workflowResult struct {
	Status    string        `json:"status"`
	Failed    *int          `json:"failed_index"`
	Error     *bridge.Error `json:"step_error"`
	Before    diff.Snapshot `json:"before"`
	After     diff.Snapshot `json:"after"`
	Completed []struct {
		ID     string `json:"step_id"`
		Result struct {
			Ref  state.Target    `json:"ref"`
			Plot json.RawMessage `json:"plot_metrics"`
		} `json:"result"`
	} `json:"completed_steps"`
}

type output struct {
	ID       string           `json:"id"`
	Ref      string           `json:"ref,omitempty"`
	Artifact *qa.Report       `json:"artifact,omitempty"`
	Warning  string           `json:"warning,omitempty"`
	CSV      *csvprep.Summary `json:"csv_summary,omitempty"`
	Plot     json.RawMessage  `json:"plot_metrics,omitempty"`
}

func (d *Daemon) workflowReport(owner *mcp.ServerSession, lease bridge.LeaseInfo, plan compiler.Plan, result workflowResult, summaries map[int]*csvprep.Summary) (map[string]any, error) {
	count := len(result.Completed)
	if count > len(plan.Steps) ||
		result.Status == "completed" && (result.Failed != nil || count != len(plan.Steps)) ||
		result.Status == "failed" && (result.Failed == nil || result.Error == nil || *result.Failed != count || count >= len(plan.Steps)) ||
		result.Status != "completed" && result.Status != "failed" {
		return nil, errors.New("invalid Origin workflow receipt")
	}
	changes := diff.Between(result.Before, result.After)
	outputs := make([]output, 0, count)
	for i, item := range result.Completed {
		if item.ID != plan.Steps[i].ID || item.Result.Ref.Kind != plan.Steps[i].Produces {
			return nil, errors.New("workflow receipt did not match the plan")
		}
		target := item.Result.Ref
		entry := output{ID: item.ID, CSV: summaries[i], Plot: item.Result.Plot}
		expectedPath, _ := plan.Instructions[i].Params["path"].(string)
		if target.Project != "" && target.Project != result.After.Project {
			entry.Warning = "stale_project"
		} else if target.Kind == "artifact" && expectedPath != target.Path {
			entry.Warning = "artifact_path_mismatch"
		} else {
			ref, _ := d.refs.Issue(owner, state.Reference{Target: target, Generation: lease.Generation, Lease: lease.LeaseID})
			entry.Ref = ref
		}
		if target.Kind == "artifact" {
			path, err := d.gate.File(expectedPath, false, false)
			if err == nil && entry.Ref != "" {
				if report, e := qa.ExportReport(path); e == nil {
					entry.Artifact = &report
				}
			}
			if entry.Artifact == nil && entry.Warning == "" {
				entry.Warning = "artifact_readback_failed"
			}
		}
		outputs = append(outputs, entry)
	}
	detail, err := json.Marshal(map[string]any{"diff": changes, "outputs": outputs})
	if err != nil {
		return nil, err
	}
	reply := d.saveResult(owner, detail)
	reply["status"], reply["completed_count"], reply["diff"] = result.Status, count, changes.Summary()
	refs := make(map[string]string)
	artifacts := map[string]any{}
	brief := map[string]any{}
	for i, item := range outputs {
		if item.Artifact != nil {
			artifacts[item.ID] = map[string]any{"path": result.Completed[i].Result.Ref.Path, "bytes": item.Artifact.SizeBytes, "sha256": item.Artifact.SHA256}
		} else if item.Warning != "" {
			reply["warning"] = item.Warning
		}
		if i < len(outputs)-3 && item.ID != "figure" && item.ID != "sheet" {
			continue
		}
		if item.Ref != "" {
			refs[item.ID] = item.Ref
		}
		o := item
		t := result.Completed[i].Result.Ref
		if t.Kind == "mat" || t.Kind == "wks" {
			brief[o.ID] = map[string]any{"shape": []int{t.Rows, t.Cols}}
		} else if t.Kind == "graph" {
			var g struct {
				Layers [][]json.RawMessage `json:"layers"`
			}
			if json.Unmarshal(o.Plot, &g) == nil && g.Layers != nil {
				n := 0
				for _, l := range g.Layers {
					n += len(l)
				}
				brief[o.ID] = map[string]any{"graph": t.Graph, "layers": len(g.Layers), "plots": n}
			}
		}
	}
	if len(artifacts) > 0 {
		reply["artifacts"] = artifacts
	}
	if len(refs) > 0 {
		reply["refs"] = refs
	}
	if len(brief) > 0 {
		reply["summary"] = brief
	}
	if len(outputs) > 0 {
		last := outputs[len(outputs)-1]
		if last.Artifact != nil {
			reply["artifact"] = last.Artifact
		}
		if last.Warning != "" {
			reply["warning"] = last.Warning
		}
	}
	if result.Failed != nil {
		reply["failed_index"] = *result.Failed
		reply["failed_step"] = plan.Steps[*result.Failed].ID
		reply["step_error"] = result.Error
	}
	return reply, nil
}

func currentReference(ref state.Reference, lease bridge.LeaseInfo) bool {
	return ref.Target.Project == "" || ref.Generation == lease.Generation && ref.Lease == lease.LeaseID
}

func staleReference() error {
	return gate.Reject("stale_reference", "The reference belongs to an earlier Bridge generation.", "", false, "obtain a new reference")
}

func refSummary(ref state.Reference) map[string]any {
	t := ref.Target
	out := map[string]any{"kind": t.Kind}
	if t.Path != "" {
		out["name"] = filepath.Base(t.Path)
	}
	if t.Book != "" {
		out["book"], out["sheet"], out["rows"], out["cols"] = t.Book, t.Sheet, t.Rows, t.Cols
	}
	if t.Graph != "" {
		out["graph"] = t.Graph
	}
	return out
}

func (d *Daemon) readResource(ctx context.Context, owner *mcp.ServerSession, handle string) (json.RawMessage, error) {
	if ref, ok := d.refs.Resolve(owner, handle); ok {
		return json.Marshal(refSummary(ref))
	}
	return d.state.read(ctx, owner, handle)
}

func (d *Daemon) inspectReference(ctx context.Context, owner *mcp.ServerSession, in inspectInput) (map[string]any, error) {
	if len(in.WindowKeys) != 0 {
		return nil, gate.Reject("contract_invalid", "Window keys are unavailable on reference scopes.", "", false, "use the windows scope")
	}
	if in.Scope == "file" {
		if in.Ref != "" || in.Row != 0 || in.Col != 0 || in.Rows != 0 || in.Cols != 0 {
			return nil, gate.Reject("contract_invalid", "File registration accepts only a CSV path.", "", false, "provide the file path")
		}
		path, err := d.compilePolicy(owner).CSV(in.Path)
		if err != nil {
			return nil, err
		}
		ref, uri := d.refs.Issue(owner, state.Reference{Target: state.Target{Kind: "file", Path: path}})
		reply := map[string]any{"ref": ref, "uri": uri}
		if f, e := os.Open(path); e == nil {
			defer f.Close()
			if st, e := f.Stat(); e == nil && st.Size() <= compiler.MaxMatrixBytes {
				h := sha256.New()
				if n, e := io.Copy(h, io.LimitReader(f, compiler.MaxMatrixBytes+1)); e == nil && n == st.Size() {
					reply["sha256"] = fmt.Sprintf("%x", h.Sum(nil))
				}
			}
		}
		return reply, nil
	}
	if in.Path != "" {
		return nil, gate.Reject("contract_invalid", "This scope accepts a reference handle.", "", false, "use a ref value")
	}
	ref, ok := d.refs.Resolve(owner, in.Ref)
	if !ok {
		return nil, gate.Reject("reference_not_found", "Reference was not issued to this session or has expired.", "", false, "obtain a current reference")
	}
	if in.Scope == "reference" {
		if in.Row != 0 || in.Col != 0 || in.Rows != 0 || in.Cols != 0 {
			return nil, gate.Reject("contract_invalid", "Slice coordinates require slice scope.", "", false, "use scope slice")
		}
		return refSummary(ref), nil
	}
	if ref.Target.Kind != "wks" && ref.Target.Kind != "mat" {
		return nil, gate.Reject("contract_invalid", "Slice requires a worksheet or matrix reference.", "", false, "choose a wks or mat reference")
	}
	if in.Row < 0 || in.Row > 100_000 || in.Col < 0 || in.Col > 255 || in.Rows < 1 || in.Rows > 12 || in.Cols < 1 || in.Cols > 8 {
		return nil, gate.Reject("size_limit", "Slice expects a valid offset and at most 12 rows and 8 columns.", "", false, "reduce the slice")
	}
	lease, err := d.gate.Ready(ctx, compiler.Capability)
	if err != nil {
		return nil, err
	}
	if !currentReference(ref, lease) {
		return nil, staleReference()
	}
	var result map[string]any
	err = d.bridge.CallInSession(ctx, lease, "l2_step", map[string]any{
		"op": "slice", "source": ref.Target, "row": in.Row, "col": in.Col, "rows": in.Rows, "cols": in.Cols,
	}, &result)
	if err != nil {
		return nil, gate.BridgeError(err, true)
	}
	return result, nil
}

func (d *Daemon) observe(ctx context.Context, lease bridge.LeaseInfo) diff.Snapshot {
	var snapshot diff.Snapshot
	if err := d.bridge.CallInSession(ctx, lease, "state_snapshot", map[string]string{"scope": "project"}, &snapshot); err != nil {
		return diff.Snapshot{}
	}
	return snapshot
}

func (d *Daemon) inspectFile(path string) (qa.Picture, error) {
	resolved, err := d.gate.File(path, false, false)
	if err != nil {
		return qa.Picture{}, err
	}
	picture, err := qa.Inspect(resolved)
	if err != nil {
		return qa.Picture{}, gate.Reject("invalid_image", "Could not validate the raster export.", "", false, "select a readable bounded PNG, JPEG or GIF")
	}
	return picture, nil
}

func (d *Daemon) newVisualTool(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{Name: "inspect_visual", Description: "Inspect raster export metadata and request an optional preview.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(_ context.Context, req *mcp.CallToolRequest, in visualInput) (*mcp.CallToolResult, any, error) {
			tool, meta, err := d.inspectVisual(req.Session, in)
			if err != nil {
				return toolError(err)
			}
			return tool, meta, nil
		})
}

func (d *Daemon) inspectVisual(owner *mcp.ServerSession, in visualInput) (*mcp.CallToolResult, qa.Report, error) {
	var empty qa.Report
	if (in.Path == "") == (in.Ref == "") || !in.Preview && (in.MaxSide != 0 || in.Crop) {
		return nil, empty, gate.Reject("contract_invalid", "Supply one path or artifact ref. Preview options require preview=true.", "", false, "correct the visual request")
	}
	path := in.Path
	if in.Ref != "" {
		ref, ok := d.refs.Resolve(owner, in.Ref)
		if !ok || ref.Target.Kind != "artifact" {
			return nil, empty, gate.Reject("reference_not_found", "Expected an artifact reference owned by this session.", "", false, "use an export artifact ref")
		}
		path = ref.Target.Path
	}
	picture, err := d.inspectFile(path)
	if err != nil || !in.Preview {
		return nil, picture.Report, err
	}
	side := in.MaxSide
	if side == 0 {
		side = 480
	}
	data, err := picture.Preview(side, in.Crop)
	if err != nil {
		return nil, empty, gate.Reject("size_limit", err.Error(), "", false, "choose max_side between 64 and 800")
	}
	return &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.ImageContent{MIMEType: "image/png", Data: data},
	}}, picture.Report, nil
}

// Only immutable, process-wide contracts belong here. Session state is never shared.
type encodedSpec struct{ URI, Name, Text string }

var specResources = sync.OnceValue(func() []encodedSpec {
	var specs []encodedSpec
	for _, record := range compiler.Resources() {
		data, err := json.Marshal(record.Body)
		if err != nil {
			panic(fmt.Errorf("encode built-in specification resource: %w", err))
		}
		specs = append(specs, encodedSpec{record.URI, record.Name, string(data)})
	}
	return specs
})

func (d *Daemon) addSpecResources(server *mcp.Server) {
	for _, record := range specResources() {
		server.AddResource(&mcp.Resource{URI: record.URI, Name: record.Name, MIMEType: "application/json"},
			func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				if req.Params.URI != record.URI {
					return nil, catalog.ErrNotFound
				}
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{
					{URI: record.URI, MIMEType: "application/json", Text: record.Text},
				}}, nil
			})
	}
}
