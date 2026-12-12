package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	catalogdata "origin-mcp/catalog/data"
	"origin-mcp/pkg/bridge"
	"origin-mcp/pkg/state"
)

type nativeFake struct {
	fakeBridge
	writes int
}

func (f *nativeFake) CallInSession(_ context.Context, _ bridge.LeaseInfo, method string, params any, result any) error {
	var body string
	switch method {
	case "ping":
		body = `{"origin_pid":1234,"capabilities":["native_review_v1"]}`
	case "native_preview":
		body = `{"digest":"` + strings.Repeat("1", 64) + `","project":"p","scope":"test","command":"example mode:=a;"}`
	case "native_execute":
		f.writes++
		body = `{"status":"observed","ref":{"project":"p","kind":"graph","graph":"G2"}}`
	}
	return json.Unmarshal([]byte(body), result)
}

func TestReviewOnlyLocal(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "X-Functions")
	t.Setenv("ORIGIN_MCP_ORIGIN_EXE", filepath.Join(root, "Origin64.exe"))
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "example.OXF"), []byte(`<OriginStorage><XFname>example</XFname><UsageCtxt><LabTalk>1.</LabTalk></UsageCtxt><vars><v1><name>mode</name><type>int</type><comboString>a:option</comboString></v1></vars></OriginStorage>`), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := catalogdata.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	b := &nativeFake{}
	d, err := New(t.Context(), db, b, root)
	if err != nil {
		t.Fatal(err)
	}
	ref, _ := d.refs.Issue(nil, state.Reference{Target: state.Target{Kind: "graph", Graph: "G1", Project: "p"}, Lease: "test-lease", Generation: "test-generation"})
	in := nativeInput{Function: "example", Sources: []string{ref}, Args: map[string]string{"mode": "a"}, Purpose: "fixture", Unknowns: "test"}
	d.confirm = func(string) bool { return false }
	if _, err := d.runNative(t.Context(), nil, in, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.runNative(t.Context(), nil, in, false); err == nil || b.writes != 0 {
		t.Fatal("unapproved execution")
	}
	ctx, cancel := context.WithCancel(t.Context())
	d.confirm = func(string) bool { cancel(); return true }
	if _, err := d.runNative(ctx, nil, in, false); err == nil || b.writes != 0 {
		t.Fatal("cancelled execution")
	}
	d.confirm = func(string) bool { return true }
	result, err := d.runNative(t.Context(), nil, in, false)
	if err != nil || b.writes != 1 || result["acceptance"] != "pending_human" {
		t.Fatal(result, err)
	}
	in.Args["mode"] = "a;exit"
	if _, err := d.runNative(t.Context(), nil, in, false); err == nil || b.writes != 1 {
		t.Fatal("invalid field")
	}
}

func TestHandoffOnly(t *testing.T) {
	root := t.TempDir()
	db, err := catalogdata.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	b := &nativeFake{}
	d, err := New(t.Context(), db, b, root)
	if err != nil {
		t.Fatal(err)
	}
	in := nativeInput{Function: "handoff", Handoff: filepath.Join(root, "sample.review.json"), Args: map[string]string{"language": "python", "text": "print(42)"}, Purpose: "manual", Unknowns: "effects"}
	result, err := d.runNative(t.Context(), nil, in, true)
	if err != nil || result["executed"] != false {
		t.Fatal(err)
	}
	if _, err = os.Stat(in.Handoff); !os.IsNotExist(err) {
		t.Fatal("dry run wrote file")
	}
	if _, err = d.runNative(t.Context(), nil, in, false); err != nil {
		t.Fatal(err)
	}
	if _, err = d.runNative(t.Context(), nil, in, false); err == nil || b.writes != 0 {
		t.Fatal("overwrite or unexpected Origin call")
	}
	in = nativeInput{Function: "template", Purpose: "reuse", Unknowns: "layout", Sources: []string{"sheet"}, Template: "a.otpu", Columns: []int{0, 1}}
	if _, _, err = prepareNative(in); err != nil {
		t.Fatal(err)
	}
	in.Template = "a.py"
	if _, _, err = prepareNative(in); err == nil {
		t.Fatal("expected extension check")
	}
}
