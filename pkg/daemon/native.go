package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"origin-mcp/pkg/gate"
	"origin-mcp/pkg/native"
	"origin-mcp/pkg/state"
)

type nativeInput struct {
	Template string            `json:"template,omitempty"`
	Handoff  string            `json:"handoff,omitempty"`
	Function string            `json:"function"`
	Sources  []string          `json:"sources"`
	Args     map[string]string `json:"args,omitempty"`
	XY       string            `json:"xy,omitempty"`
	Columns  []int             `json:"columns,omitempty"`
	Purpose  string            `json:"purpose"`
	Unknowns string            `json:"unknowns"`
}

var scalar = regexp.MustCompile(`^[+-]?[0-9]+(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)
var explanation = regexp.MustCompile(`^[^\x00-\x1f\x7f\x{202a}-\x{202e}\x{2066}-\x{2069}]{1,180}$`)

func prepareNative(in nativeInput) (map[string]any, string, error) {
	if !explanation.MatchString(in.Purpose) || !explanation.MatchString(in.Unknowns) || len(in.Sources) < 1 || len(in.Sources) > 8 {
		return nil, "", errors.New("explain purpose, unknown effects and provide 1–8 live references")
	}
	if in.Function == "template" {
		if len(in.Sources) != 1 || len(in.Columns) != 2 || slices.Min(in.Columns) < 0 || slices.Max(in.Columns) > 255 || in.Columns[0] == in.Columns[1] || in.XY != "" || len(in.Args) > 0 || !strings.EqualFold(filepath.Ext(in.Template), ".otpu") {
			return nil, "", errors.New("template requires .otpu, one source and two columns")
		}
		return map[string]any{"function": "template", "xy": "xy", "columns": in.Columns}, "", nil
	}
	if in.Template != "" || in.Handoff != "" {
		return nil, "", errors.New("unexpected file field")
	}
	names := []string{}
	for k := range in.Args {
		if !native.Identifier.MatchString(k) {
			return nil, "", errors.New("invalid field")
		}
		names = append(names, k)
	}
	sort.Strings(names)
	if in.XY != "" {
		if _, dup := in.Args[in.XY]; dup || !native.Identifier.MatchString(in.XY) || len(in.Sources) != 1 || len(in.Columns) != 2 || in.Columns[0] == in.Columns[1] || slices.Min(in.Columns) < 0 || slices.Max(in.Columns) > 255 {
			return nil, "", errors.New("xy requires one sheet and two distinct zero-based columns")
		}
		names = append(names, in.XY)
	} else if len(in.Columns) != 0 {
		return nil, "", errors.New("columns require xy")
	}
	if len(names) == 0 {
		return nil, "", errors.New("specify native fields")
	}
	def, err := native.Lookup(in.Function, names)
	if err != nil {
		return nil, "", err
	}
	if def.LT != "1" && def.LT != "1." {
		return nil, "", errors.New("definition does not declare LabTalk invocation")
	}
	var details strings.Builder
	for _, f := range def.Selected {
		v := in.Args[f.Name]
		if f.Name == in.XY {
			if f.Type != "XYRange" {
				return nil, "", errors.New("expected XYRange")
			}
			v = fmt.Sprint(in.Columns)
		} else {
			ok := false
			if f.Choices != "" {
				for _, item := range strings.Split(f.Choices, "|") {
					key, _, _ := strings.Cut(item, ":")
					if key == v && (native.Identifier.MatchString(v) || scalar.MatchString(v)) {
						ok = true
					}
				}
			} else if scalar.MatchString(v) {
				x, e := strconv.ParseFloat(v, 64)
				ok = e == nil && math.Abs(x) <= 1e9 && (f.Type == "double" || f.Type == "int" && math.Trunc(x) == x)
			}
			if !ok {
				return nil, "", fmt.Errorf("unsupported or undeclared scalar for %s", f.Name)
			}
		}
		label := f.Label
		if label == "" {
			label = f.Meaning
		}
		if label == "" {
			label = "无字段说明，请核对"
		}
		fmt.Fprintf(&details, "%s = %s  %s\n", f.Name, v, label)
	}
	return map[string]any{"function": def.Name, "args": in.Args, "xy": in.XY, "columns": in.Columns, "definition": def.Digest}, details.String(), nil
}

type nativePreview struct {
	Digest  string `json:"digest"`
	Scope   string `json:"scope"`
	Project string `json:"project"`
	Command string `json:"command"`
}

func (d *Daemon) runNative(ctx context.Context, owner *mcp.ServerSession, in nativeInput, dry bool) (map[string]any, error) {
	if in.Function == "handoff" {
		return d.handoff(in, dry)
	}
	params, fields, err := prepareNative(in)
	if err != nil {
		return nil, gate.Reject("contract_invalid", err.Error(), "", false)
	}
	if in.Function == "template" {
		path, e := d.gate.File(in.Template, false, false)
		if e != nil {
			return nil, e
		}
		if !strings.EqualFold(filepath.Ext(path), ".otpu") || strings.ContainsAny(path, "\r\n%$;") {
			return nil, gate.Reject("path_denied", "Expected local .otpu file.", "", false)
		}
		data, e := os.ReadFile(path)
		if e != nil || len(data) == 0 {
			return nil, gate.Reject("path_denied", "Unreadable template.", "", false)
		}
		params["template"] = path
		params["definition"] = fmt.Sprintf("%x", sha256.Sum256(data))
		fields = fmt.Sprintf("OTPU %s (SHA-256 %s)", path, params["definition"])
	}
	release, err := d.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	lease, err := d.gate.Ready(ctx, "native_review_v1")
	if err != nil {
		return nil, err
	}
	var sources []state.Target
	kind := "graph"
	if in.XY != "" || in.Function == "template" {
		kind = "wks"
	}
	for _, handle := range in.Sources {
		ref, ok := d.refs.Resolve(owner, handle)
		if !ok || ref.Target.Kind != kind || ref.Target.Project == "" || !currentReference(ref, lease) {
			return nil, staleReference()
		}
		sources = append(sources, ref.Target)
	}
	params["sources"] = sources
	var preview nativePreview
	if err = d.bridge.CallInSession(ctx, lease, "native_preview", params, &preview); err != nil {
		return nil, gate.BridgeError(err, false)
	}
	if len(preview.Digest) != 64 || preview.Project == "" || preview.Command == "" {
		return nil, errors.New("incomplete preview")
	}
	if dry {
		return map[string]any{"status": "needs_human_permission", "preview": preview, "fields": fields}, nil
	}
	expiry := time.Now().Add(90 * time.Second)
	prompt := fmt.Sprintf("仅此一次 · Origin PID %d · 90 秒内有效\n%s\n%s\n%s\nAgent 目的：%s\n未知：%s\n按当前用户权限运行，可能影响整个工程或外部文件。仅在可信临时工程中同意。\n批准执行不代表验收。\n%s", lease.OriginPID, preview.Scope, preview.Command, fields, in.Purpose, in.Unknowns, preview.Digest)
	if len([]rune(prompt)) > 1500 || d.confirm == nil || !d.confirm(prompt) {
		return nil, gate.Reject("permission_denied", "No local permission for this operation.", "", false)
	}
	if ctx.Err() != nil || !time.Now().Before(expiry) {
		return nil, gate.Reject("permission_expired", "Review expired or cancelled.", "", false)
	}
	params["digest"] = preview.Digest
	params["expires"] = expiry.Unix()
	var raw json.RawMessage
	if err = d.bridge.CallInSession(ctx, lease, "native_execute", params, &raw); err != nil {
		return nil, gate.BridgeError(err, true)
	}
	var result struct {
		Ref    state.Target `json:"ref"`
		Status string       `json:"status"`
		Issues []string     `json:"unverified"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return nil, gate.Reject("outcome_unknown", "Check project before retrying.", "", false)
	}
	reply := d.saveResult(owner, raw)
	reply["status"], reply["acceptance"], reply["review_id"] = result.Status, "pending_human", preview.Digest
	reply["unverified"] = result.Issues
	if result.Ref.Kind == "graph" && result.Ref.Graph != "" && result.Ref.Project == preview.Project {
		id, _ := d.refs.Issue(owner, state.Reference{Target: result.Ref, Lease: lease.LeaseID, Generation: lease.Generation})
		reply["refs"] = map[string]string{"figure": id}
	}
	return reply, nil
}

// Write an inert human-readable handoff. Never evaluate client-supplied code.
func (d *Daemon) handoff(in nativeInput, dry bool) (map[string]any, error) {
	if len(in.Sources) != 0 || len(in.Columns) != 0 || in.XY != "" || in.Template != "" || !explanation.MatchString(in.Purpose) || !explanation.MatchString(in.Unknowns) || len(in.Args) != 2 || !slices.Contains([]string{"python", "labtalk"}, in.Args["language"]) || len(in.Args["text"]) == 0 || len(in.Args["text"]) > 16384 || !strings.HasSuffix(in.Handoff, ".review.json") {
		return nil, gate.Reject("contract_invalid", "Expected purpose, unknowns, args {language, text} and new .review.json handoff path.", "", false)
	}
	path, err := d.gate.File(in.Handoff, true, false)
	if err != nil {
		return nil, err
	}
	content, err := json.MarshalIndent(map[string]any{"status": "manual_review_only", "warning": "Untrusted proposal. Review effects and permissions before manual execution. Return exported PNG through inspect_visual.", "proposal": in}, "", "  ")
	if err != nil {
		return nil, err
	}
	result := map[string]any{"status": "manual_review_only", "sha256": fmt.Sprintf("%x", sha256.Sum256(content)), "executed": false}
	if dry {
		return result, nil
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return nil, e
	}
	_, e = f.Write(content)
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	return result, e
}
