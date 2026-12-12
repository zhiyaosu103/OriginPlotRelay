package daemon

import (
	"encoding/json"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"origin-mcp/pkg/bridge"
	"origin-mcp/pkg/state"
)

func (d *Daemon) issueActionWorksheetRef(owner *mcp.ServerSession, lease bridge.LeaseInfo, raw json.RawMessage) (string, error) {
	var receipt struct {
		Target state.Target `json:"target"`
	}
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return "", err
	}
	return d.issueWorksheetRef(owner, lease, receipt.Target)
}

func (d *Daemon) issueWorksheetRef(owner *mcp.ServerSession, lease bridge.LeaseInfo, target state.Target) (string, error) {
	if target.Kind != "wks" || target.Project == "" || target.Book == "" || target.Sheet < 1 {
		return "", errors.New("invalid Origin worksheet receipt")
	}
	ref, _ := d.refs.Issue(owner, state.Reference{Target: target, Generation: lease.Generation, Lease: lease.LeaseID})
	return ref, nil
}

func (d *Daemon) issueCloneRefs(owner *mcp.ServerSession, lease bridge.LeaseInfo, raw json.RawMessage) ([]string, error) {
	var receipt struct {
		Targets []state.Target `json:"targets"`
	}
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return nil, err
	}
	if len(receipt.Targets) < 1 || len(receipt.Targets) > 4 {
		return nil, errors.New("invalid Origin clone worksheet receipt")
	}
	refs := make([]string, len(receipt.Targets))
	for i, target := range receipt.Targets {
		ref, err := d.issueWorksheetRef(owner, lease, target)
		if err != nil {
			return nil, err
		}
		refs[i] = ref
	}
	return refs, nil
}
