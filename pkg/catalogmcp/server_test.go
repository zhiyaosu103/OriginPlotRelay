package catalogmcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	catalogdata "origin-mcp/catalog/data"
	"origin-mcp/pkg/catalog"
	"origin-mcp/pkg/catalogmcp"
)

func connect(t *testing.T, server *mcp.Server) *mcp.ClientSession {
	t.Helper()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "m2-test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestLookupAndReadAllResources(t *testing.T) {
	db, err := catalogdata.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	server := mcp.NewServer(&mcp.Implementation{Name: "origin-test", Version: "1"}, nil)
	catalogmcp.Register(server, db, nil)
	client := connect(t, server)
	tools, err := client.ListTools(t.Context(), nil)
	if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != "lookup_contract" {
		t.Fatalf("tools/list: %v, %v", tools, err)
	}
	templates, err := client.ListResourceTemplates(t.Context(), nil)
	if err != nil || len(templates.ResourceTemplates) != 4 {
		t.Fatalf("resources/templates/list: %v, %v", templates, err)
	}
	match, err := client.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "lookup_contract", Arguments: map[string]any{"query": "双Ｙ轴", "kind": "contract", "limit": 3},
	})
	if err != nil || match.IsError {
		t.Fatalf("tools/call: %v, %v", match, err)
	}
	var output struct {
		Matches []map[string]json.RawMessage `json:"matches"`
	}
	wire, err := json.Marshal(match.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(wire, &output); err != nil || len(output.Matches) == 0 {
		t.Fatalf("invalid lookup output %s: %v", wire, err)
	}
	for _, fields := range output.Matches {
		if len(fields) != 5 || fields["execution"] == nil || fields["uri"] == nil || fields["title"] == nil || fields["scenes"] == nil || fields["summary"] == nil {
			t.Fatalf("lookup must return URI, title, scenes, summary and execution: %s", wire)
		}
	}

	resources, _, err := catalog.ReadSources("../..")
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, resource := range resources {
		result, err := client.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: resource.URI})
		if err != nil {
			t.Fatalf("resources/read %s: %v", resource.URI, err)
		}
		if len(result.Contents) != 1 {
			t.Fatalf("%s contains %d entries", resource.URI, len(result.Contents))
		}
		content := result.Contents[0]
		if content.URI != resource.URI || content.MIMEType != resource.MIMEType {
			t.Fatalf("wrong resource metadata for %s: %+v", resource.URI, content)
		}
		if resource.MIMEType == "application/json" && !json.Valid([]byte(content.Text)) {
			t.Fatalf("invalid JSON content at %s", resource.URI)
		}
		if resource.Kind == "contract" {
			var doc struct {
				Execution catalogmcp.Execution `json:"execution"`
			}
			if err := json.Unmarshal([]byte(content.Text), &doc); err != nil || doc.Execution.Status == "" {
				t.Fatalf("missing execution info: %s", resource.URI)
			}
			counts[doc.Execution.Status]++
		}
		if resource.MIMEType == "text/markdown" && !strings.HasPrefix(content.Text, "# ") {
			t.Fatalf("invalid markdown content at %s", resource.URI)
		}
	}
	if counts["guarded"] == 0 || counts["via_spec"] == 0 || counts["reference_only"] == 0 {
		t.Fatalf("missing execution categories: %v", counts)
	}
	t.Logf("read %d catalog resources over MCP, contracts: %v", len(resources), counts)
	for _, uri := range []string{"origin://contracts/plot/absent", "origin://contracts/plot/PLOT_DUAL_Y",
		"origin://contracts/plot/plot_dual_y?x=1", "origin://state/absent"} {
		if _, err := client.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri}); err == nil {
			t.Fatalf("unexpected resource %s", uri)
		}
	}
}

func TestStateReaderGetsTheRequestingSession(t *testing.T) {
	db, err := catalogdata.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	server := mcp.NewServer(&mcp.Implementation{Name: "origin-test", Version: "1"}, nil)
	var owner atomic.Pointer[mcp.ServerSession]
	mcp.AddTool(server, &mcp.Tool{Name: "issue_handle"}, func(_ context.Context, req *mcp.CallToolRequest, in struct{}) (*mcp.CallToolResult, struct{}, error) {
		owner.Store(req.Session)
		return nil, struct{}{}, nil
	})
	catalogmcp.Register(server, db, func(_ context.Context, session *mcp.ServerSession, handle string) (json.RawMessage, error) {
		if handle != "Graph1" || session != owner.Load() {
			return nil, catalog.ErrNotFound
		}
		return json.RawMessage(`{"graphs":["Graph1"]}`), nil
	})
	first, second := connect(t, server), connect(t, server)
	if result, err := first.CallTool(t.Context(), &mcp.CallToolParams{Name: "issue_handle"}); err != nil || result.IsError {
		t.Fatalf("issue handle: %v %v", result, err)
	}
	req := &mcp.ReadResourceParams{URI: "origin://state/Graph1"}
	if result, err := first.ReadResource(t.Context(), req); err != nil || result.Contents[0].Text != `{"graphs":["Graph1"]}` {
		t.Fatalf("owner could not read state: %v %v", result, err)
	}
	if _, err := second.ReadResource(t.Context(), req); err == nil {
		t.Fatal("state read by another session")
	}
}

func TestDaemonFirstRoute(t *testing.T) {
	db, err := catalogdata.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	server := mcp.NewServer(&mcp.Implementation{Name: "origin-test", Version: "1"}, nil)
	catalogmcp.Register(server, db, func(context.Context, *mcp.ServerSession, string) (json.RawMessage, error) {
		return nil, catalog.ErrNotFound
	})
	c := connect(t, server)
	lookup := func(q string, docs bool) []catalogmcp.Match {
		r, e := c.CallTool(t.Context(), &mcp.CallToolParams{Name: "lookup_contract", Arguments: map[string]any{"query": q, "include_docs": docs, "compact": true}})
		if e != nil || r.IsError {
			t.Fatal(q, e, r)
		}
		b, _ := json.Marshal(r.StructuredContent)
		var out catalogmcp.LookupResult
		if e = json.Unmarshal(b, &out); e != nil {
			t.Fatal(e)
		}
		return out.Matches
	}
	for _, q := range []string{"热图", "三元图", "双Y轴", "多面板", "工作流", "figure_spec"} {
		m := lookup(q, false)
		spec := "figure_spec"
		if q == "工作流" {
			spec = "workflow_spec"
		}
		if len(m) != 1 || m[0].Execution.Tool != "run_batch" || !strings.HasSuffix(m[0].Execution.Spec, spec) {
			t.Fatalf("%s: %+v", q, m)
		}
	}
	if len(lookup("noSuchFunctionM10", false)) > 0 {
		t.Fatal("invented route")
	}
	docs := lookup("plot", true)
	for _, d := range docs {
		if d.Execution.Status == "reference_only" {
			if len(lookup(d.URI, false)) != 1 {
				t.Fatal(d.URI)
			}
			return
		}
	}
	t.Fatal("reference access missing")
}
