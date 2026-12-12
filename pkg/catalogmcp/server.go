package catalogmcp

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"origin-mcp/pkg/catalog"
	"origin-mcp/pkg/compiler"
	"origin-mcp/pkg/gate"
	"origin-mcp/pkg/native"
)

type LookupInput struct {
	IncludeDocs   bool     `json:"include_docs,omitempty" jsonschema:"Include reference-only contracts and documentation."`
	NativeFields  []string `json:"native_fields,omitempty" jsonschema:"With query native:NAME, select at most 16 X-Function fields."`
	Compact       bool     `json:"compact,omitempty" jsonschema:"Omit summaries and scene lists while retaining routing and capability requirements."`
	Query         string   `json:"query" jsonschema:"An exact origin:// URI or a short Chinese or English term."`
	Domain        string   `json:"domain,omitempty" jsonschema:"Filter by core, data, plot, or analysis."`
	Scene         string   `json:"scene,omitempty" jsonschema:"Filter by applicable scene."`
	Kind          string   `json:"kind,omitempty" jsonschema:"Filter by contract, style, or doc."`
	ClientVersion int      `json:"client_version,omitempty" jsonschema:"Maximum compatible Origin version at millionth scale, e.g. 10400131."`
	MinVersion    int      `json:"min_version,omitempty" jsonschema:"Filter resources whose minimum version is at least this value."`
	PlotFamily    string   `json:"plot_family,omitempty" jsonschema:"Exact plot family, e.g. dual_y or contour."`
	Limit         int      `json:"limit,omitempty" jsonschema:"Maximum number of matches, 1 to 50. Defaults to 3 for execution routes, 10 for catalog search."`
	Offset        int      `json:"offset,omitempty" jsonschema:"Number of ranked matches to skip."`
}

type LookupResult struct {
	Native  *native.Definition `json:"native,omitempty"`
	Matches []Match            `json:"matches"`
}

type Match struct {
	catalog.Entry
	Execution Execution `json:"execution"`
}
type Execution struct {
	Status   string `json:"status"`
	Tool     string `json:"tool,omitempty"`
	Spec     string `json:"spec,omitempty"`
	Mapping  string `json:"mapping,omitempty"`
	Requires string `json:"requires,omitempty"`
}

func execution(uri string) Execution {
	if tool := gate.RouteTool(uri); tool != "" {
		return Execution{Status: "guarded", Tool: tool}
	}
	if strings.HasPrefix(uri, "origin://contracts/plot/") {
		name := strings.TrimPrefix(uri, "origin://contracts/plot/")
		if hint := compiler.PlotMapping(name); hint != "" {
			return Execution{Status: "via_spec", Tool: "run_batch", Spec: compiler.FigureURI, Mapping: hint, Requires: compiler.NativeGraphCapability}
		}
	}
	return Execution{Status: "reference_only"}
}

// StateReader resolves daemon-owned handles for the requesting MCP session.
type StateReader func(context.Context, *mcp.ServerSession, string) (json.RawMessage, error)

var stateHandle = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func Register(server *mcp.Server, database *catalog.Catalog, readState StateReader) {
	register(server, database, readState, nil)
}

func RegisterListed(server *mcp.Server, database *catalog.Catalog, readState StateReader, listed []mcp.Resource) {
	register(server, database, readState, listed)
}

func register(server *mcp.Server, database *catalog.Catalog, readState StateReader, listed []mcp.Resource) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "lookup_contract",
		Description: "Find guarded tools or a run_batch spec. Read execution.spec before use. Exact URI or include_docs for references. native:NAME for local metadata.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in LookupInput) (*mcp.CallToolResult, any, error) {
		query := strings.TrimSpace(in.Query)
		if strings.HasPrefix(query, "native:") && readState != nil {
			d, err := native.Lookup(strings.TrimPrefix(query, "native:"), in.NativeFields)
			if err != nil {
				return nil, LookupResult{}, err
			}
			return nil, LookupResult{Matches: []Match{}, Native: &d}, nil
		}
		routed := readState != nil && !in.IncludeDocs && (in.Kind == "" || in.Kind == "contract") && !strings.HasPrefix(strings.ToLower(query), "origin://")
		if routed {
			switch strings.ToLower(query) {
			case "figure_spec", "figurespec", "绘图", "出图", "科研绘图":
				query = compiler.FigureURI
			case "workflow_spec", "workflowspec", "工作流":
				query = compiler.WorkflowURI
			case "热图", "矩阵热图", "散点图", "折线图", "三元图", "多面板", "边缘投影", "等高线图", "双y轴":
				query = compiler.FigureURI
			}
		}
		// The two live specs are daemon resources and are outside the frozen SQLite catalog.
		if readState != nil && (query == compiler.FigureURI || query == compiler.WorkflowURI) {
			if in.Limit < 0 || in.Limit > 50 || in.Offset < 0 || in.MinVersion < 0 || in.ClientVersion < 0 {
				return nil, nil, errors.New("invalid catalog limits or version")
			}
			if in.Offset != 0 || in.PlotFamily != "" || in.MinVersion != 0 || (in.Kind != "" && in.Kind != "contract") {
				return nil, LookupResult{Matches: []Match{}}, nil
			}
			domain, title, capability := "plot", "Origin FigureSpec", compiler.NativeGraphCapability
			if query == compiler.WorkflowURI {
				domain, title, capability = "core", "Origin WorkflowSpec", compiler.Capability
			}
			if (in.Domain == "" || in.Domain == domain) && (in.Scene == "" || in.Scene == "plot" || in.Scene == "core" || in.Scene == "data" || in.Scene == "analysis") {
				entry := catalog.Entry{URI: query, Title: title}
				if !in.Compact {
					entry.Summary = "Read the live schema and example before calling run_batch."
					entry.Scenes = []string{"core", "data", "plot", "analysis"}
				}
				return nil, LookupResult{Matches: []Match{{entry, Execution{Status: "via_spec", Tool: "run_batch", Spec: query, Requires: capability}}}}, nil
			}
			return nil, LookupResult{Matches: []Match{}}, nil
		}
		filters := catalog.Filters{
			Domain: in.Domain, Scene: in.Scene, Kind: in.Kind, ClientVersion: in.ClientVersion,
			MinVersion: in.MinVersion, PlotFamily: in.PlotFamily, Limit: in.Limit, Offset: in.Offset,
		}
		var matches []catalog.Entry
		var err error
		if routed {
			matches, err = routes(ctx, database, query, filters)
		} else {
			matches, err = database.Lookup(ctx, query, filters)
		}
		out := make([]Match, 0, len(matches))
		for _, m := range matches {
			if in.Compact {
				m.Summary = ""
				m.Scenes = nil
			}
			out = append(out, Match{m, execution(m.URI)})
		}
		return nil, LookupResult{Matches: out}, err
	})
	readCatalog := func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		uri := req.Params.URI
		resource, err := database.Read(ctx, uri)
		if errors.Is(err, catalog.ErrNotFound) {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		if err != nil {
			return nil, err
		}
		text := string(resource.Body)
		if resource.Kind == "contract" {
			var doc map[string]json.RawMessage
			if err := json.Unmarshal(resource.Body, &doc); err != nil {
				return nil, err
			}
			doc["execution"], err = json.Marshal(execution(uri))
			if err != nil {
				return nil, err
			}
			body, err := json.Marshal(doc)
			if err != nil {
				return nil, err
			}
			text = string(body)
		}
		if resource.MIMEType == "text/markdown" {
			if err := json.Unmarshal(resource.Body, &text); err != nil {
				return nil, err
			}
		}
		return resourceResult(uri, resource.MIMEType, text), nil
	}
	for _, template := range []mcp.ResourceTemplate{
		{Name: "Origin contract", URITemplate: "origin://contracts/{domain}/{action}", MIMEType: "application/json"},
		{Name: "Origin 2027 plot style", URITemplate: "origin://styles/2027/{category}", MIMEType: "application/json"},
		{Name: "Origin 2027 documentation", URITemplate: "origin://docs/2027/{family}/{+path}"},
	} {
		server.AddResourceTemplate(&template, readCatalog)
	}
	for _, resource := range listed {
		server.AddResource(&resource, readCatalog)
	}
	server.AddResourceTemplate(&mcp.ResourceTemplate{
		Name: "Origin session state", URITemplate: "origin://state/{handle}", MIMEType: "application/json",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		uri := req.Params.URI
		handle, _ := strings.CutPrefix(uri, "origin://state/")
		if readState == nil || !stateHandle.MatchString(handle) {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		body, err := readState(ctx, req.Session, handle)
		if errors.Is(err, catalog.ErrNotFound) {
			return nil, mcp.ResourceNotFoundError(uri)
		}
		if err != nil {
			return nil, err
		}
		if !json.Valid(body) {
			return nil, errors.New("invalid Origin session state")
		}
		return resourceResult(uri, "application/json", string(body)), nil
	})
}

func resourceResult(uri, mimeType, text string) *mcp.ReadResourceResult {
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: mimeType, Text: text}}}
}

// Filter and deduplicate before applying the caller's offset. Keep distinct mappings.
func routes(ctx context.Context, db *catalog.Catalog, q string, f catalog.Filters) ([]catalog.Entry, error) {
	if f.Offset < 0 || f.Limit < 0 || f.Limit > 50 {
		return nil, errors.New("invalid lookup page")
	}
	limit, skip := f.Limit, f.Offset
	if limit == 0 {
		limit = 3
	}
	f.Kind, f.Offset, f.Limit = "contract", 0, 50
	seen := map[string]bool{}
	var entries []catalog.Entry
	for {
		page, err := db.Lookup(ctx, q, f)
		if err != nil {
			return nil, err
		}
		for _, item := range page {
			e := execution(item.URI)
			if e.Status == "reference_only" {
				continue
			}
			key := item.URI
			if e.Status == "via_spec" {
				key = e.Spec + "|" + e.Mapping
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			if skip > 0 {
				skip--
				continue
			}
			entries = append(entries, item)
			if len(entries) == limit {
				return entries, nil
			}
		}
		if len(page) < 50 {
			return entries, nil
		}
		f.Offset += 50
	}
}
