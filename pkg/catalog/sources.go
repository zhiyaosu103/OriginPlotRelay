package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const upstreamRoot = "third-party/origin-mcp"
const upstreamCommit = "ddab4420ccc7d17c056285b3b75191b1b81e48e5"
const origin2027Version = 10400131

type upstreamTool struct {
	Name        string
	Description string
	Source      string
	Schema      json.RawMessage
	Example     json.RawMessage
}

type analysisAdapter struct {
	Name       string
	XFunction  string `json:"x_function"`
	Aliases    []string
	MinVersion float64 `json:"minimum_origin_version"`
}

func BuildFromSources(ctx context.Context, root, output string) error {
	resources, synonyms, err := ReadSources(root)
	if err != nil {
		return err
	}
	return Build(ctx, output, resources, synonyms)
}

func ReadSources(root string) ([]Resource, []Synonym, error) {
	var upstream struct {
		Tools    []upstreamTool
		Adapters map[string]json.RawMessage
	}
	if err := readJSON(root, "catalog/upstream-tools.json", &upstream); err != nil {
		return nil, nil, err
	}
	if len(upstream.Tools) < 136 || len(upstream.Adapters) == 0 {
		return nil, nil, fmt.Errorf("incomplete upstream export: %d tools and %d adapters", len(upstream.Tools), len(upstream.Adapters))
	}
	var terms struct {
		Synonyms []Synonym
		Tools    map[string][]string
	}
	if err := readJSON(root, "catalog/search-terms.json", &terms); err != nil {
		return nil, nil, err
	}
	resources := make([]Resource, 0, len(upstream.Tools))
	knownTools := make(map[string]bool)
	adapterVersions := make(map[string]int)
	for name, body := range upstream.Adapters {
		var adapter analysisAdapter
		if err := json.Unmarshal(body, &adapter); err != nil {
			return nil, nil, fmt.Errorf("adapter %s: %w", name, err)
		}
		minVersion := int(math.Round(adapter.MinVersion * 1e6))
		adapterVersions[name] = minVersion
		r := document("analysis-adapters/"+name, "analysis", []string{"analysis"},
			name+" X-Function adapter", "Analysis adapter metadata for "+adapter.XFunction+".",
			reference(upstreamRoot+"/src/origin_mcp/analysis_adapters.py"), body,
			append([]string{name, adapter.XFunction}, adapter.Aliases...))
		r.MinVersion = minVersion
		resources = append(resources, r)
	}
	for _, tool := range upstream.Tools {
		action, ok := strings.CutPrefix(tool.Name, "origin_")
		if !ok {
			return nil, nil, fmt.Errorf("non-Origin tool in export: %q", tool.Name)
		}
		knownTools[action] = true
		domain, scenes := toolFacets(tool.Source, action)
		source := reference(upstreamRoot + "/" + tool.Source)
		body, err := json.Marshal(map[string]any{
			"name": tool.Name, "domain": domain, "description": tool.Description,
			"input_schema": tool.Schema, "example": tool.Example, "scenes": scenes, "source": source,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("tool %s: %w", tool.Name, err)
		}
		title := strings.ReplaceAll(action, "_", " ")
		summary := strings.TrimSpace(strings.SplitN(strings.TrimSpace(tool.Description), "\n", 2)[0])
		if summary == "" {
			return nil, nil, fmt.Errorf("tool %s has no summary", tool.Name)
		}
		resources = append(resources, Resource{
			Entry: Entry{URI: "origin://contracts/" + domain + "/" + action, Title: title, Scenes: scenes, Summary: summary},
			Kind:  "contract", Domain: domain, MinVersion: adapterVersions[action],
			PlotFamily: plotFamily(action), SearchTerms: append([]string{action}, terms.Tools[action]...),
			MIMEType: "application/json", Body: body, Source: source,
		})
	}
	for action := range terms.Tools {
		if !knownTools[action] {
			return nil, nil, fmt.Errorf("search keywords reference unknown tool %q", action)
		}
	}
	docs, err := readReferences(root)
	if err != nil {
		return nil, nil, err
	}
	return append(resources, docs...), terms.Synonyms, nil
}

func toolFacets(path, action string) (string, []string) {
	if strings.HasPrefix(action, "plot_") && path != "src/origin_mcp/tools/knowledge.py" {
		return "plot", []string{"plot"}
	}
	if action == "clone_import" {
		return "data", []string{"data"}
	}
	switch strings.TrimSuffix(filepath.Base(path), ".py") {
	case "worksheet", "transform", "matrix_image":
		return "data", []string{"data"}
	case "plotting_basic", "plotting_plot_ids", "plotting_routing", "graph", "templates", "figurespec":
		return "plot", []string{"plot"}
	case "analysis", "peaks", "expert":
		return "analysis", []string{"analysis"}
	default:
		return "core", []string{"core"}
	}
}

func plotFamily(action string) string {
	switch action {
	case "plot_auto", "plot_chart_atlas", "plot_from_range", "plot_matrix_id", "plot_table_id",
		"plot_style_capabilities", "plot_style_setter_coverage", "plot_type_coverage":
		return ""
	}
	family, _ := strings.CutPrefix(action, "plot_")
	if family == action {
		return ""
	}
	return family
}

func readReferences(root string) ([]Resource, error) {
	stylePath := upstreamRoot + "/src/origin_mcp/style_capabilities"
	entries, err := os.ReadDir(filepath.Join(root, stylePath))
	if err != nil {
		return nil, err
	}
	resources := make([]Resource, 0, len(entries))
	for _, file := range entries {
		if filepath.Ext(file.Name()) != ".json" || file.IsDir() {
			continue
		}
		path := stylePath + "/" + file.Name()
		var capabilities []struct {
			Name    string
			Aliases []string
		}
		raw, err := readJSONFile(root, path, &capabilities)
		if err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(file.Name(), ".json")
		tags := []string{name}
		for _, capability := range capabilities {
			tags = append(tags, capability.Name)
			tags = append(tags, capability.Aliases...)
		}
		resources = append(resources, Resource{
			Entry: Entry{URI: "origin://styles/2027/" + name, Title: name + " plot style capabilities",
				Scenes: []string{"plot"}, Summary: "Upstream style parameters, setter routes and readback fields."},
			Kind: "style", Domain: "plot", SearchTerms: tags, MIMEType: "application/json",
			Body: raw, Source: reference(path),
		})
	}

	docs, err := officialDocs(root)
	if err != nil {
		return nil, err
	}
	resources = append(resources, docs...)
	for _, item := range []struct{ path, title, summary, source, family string }{
		{"violin", "Violin plot", "Origin graph types for comparing the shape of distributions across worksheet columns.",
			"https://docs.originlab.com/origin-help/violin-plot/", "violin"},
		{"error-band", "Error band graph", "Origin graph with an uncertainty band from one or two Y error columns.",
			"https://docs.originlab.com/origin-help/error-band-graph/", "error_band"},
	} {
		body, err := json.Marshal(map[string]string{"title": item.title, "summary": item.summary, "url": item.source})
		if err != nil {
			return nil, err
		}
		r := document("origin-help/"+item.path, "plot", []string{"plot"}, item.title, item.summary,
			item.source, body, []string{item.family})
		r.PlotFamily = item.family
		resources = append(resources, r)
	}
	local := []struct {
		Path, URI, Domain, Title, Summary, MIME string
		tags                                    []string
	}{
		{"catalog/origin-2027-runtime.json", "origin://docs/2027/originpro-api/runtime-reflection", "core",
			"OriginPro 2027 runtime reflection", "Live Python, originpro and public API signatures captured on OriginPro 2027.",
			"application/json", []string{"runtime reflection Python signatures"}},
		{"catalog/baseline.md", "origin://docs/2027/native/baseline", "core",
			"OriginPro 2027 native baseline", "Machine evidence for Matrix JSON, Hexbin and Data Connector clone import.",
			"text/markdown", []string{"matrix json", "clone import", "data connector", "hexbin"}},
		{"catalog/style.json", "origin://styles/2027/global", "plot",
			"OriginPro 2027 global plot styles", "Machine readback of symbol size and line width applied at graph-page level.",
			"application/json", []string{"global style", "graph theme", "ApplyFormat", "symbol size", "line width"}},
	}
	for _, item := range local {
		raw, err := os.ReadFile(filepath.Join(root, item.Path))
		if err != nil {
			return nil, err
		}
		if item.MIME == "text/markdown" {
			raw, err = json.Marshal(string(raw))
			if err != nil {
				return nil, err
			}
		}
		kind := "doc"
		if strings.HasPrefix(item.URI, "origin://styles/") {
			kind = "style"
		}
		scenes := []string{item.Domain}
		if item.Path == "catalog/baseline.md" {
			scenes = []string{"core", "data", "plot"}
		}
		resources = append(resources, Resource{
			Entry: Entry{URI: item.URI, Title: item.Title, Scenes: scenes, Summary: item.Summary},
			Kind:  kind, Domain: item.Domain, MinVersion: origin2027Version, SearchTerms: item.tags,
			MIMEType: item.MIME, Body: raw, Source: item.Path,
		})
	}
	return resources, nil
}

func officialDocs(root string) ([]Resource, error) {
	const path = upstreamRoot + "/src/origin_mcp/official_docs.generated.json"
	var manifest struct{ Pages []json.RawMessage }
	if err := readJSON(root, path, &manifest); err != nil {
		return nil, err
	}
	resources := make([]Resource, 0, len(manifest.Pages))
	for _, body := range manifest.Pages {
		var page struct {
			Family   string `json:"doc_family"`
			Path     string
			Title    string
			Summary  string
			URL      string
			Keywords []string
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, err
		}
		_, path, _ := strings.Cut(page.Path, "/")
		if path == "" {
			path = "overview"
		}
		domain := "core"
		if page.Family == "x_function" {
			domain = "analysis"
		}
		resources = append(resources, document(slugPath(page.Family)+"/"+slugPath(path), domain, []string{domain},
			page.Title, page.Summary, page.URL, body, page.Keywords))
	}
	return resources, nil
}

var slugCharacters = regexp.MustCompile(`[^a-z0-9_/-]+`)

func slugPath(s string) string {
	segments := strings.Split(slugCharacters.ReplaceAllString(strings.ToLower(s), "-"), "/")
	for i, segment := range segments {
		segment = strings.Trim(segment, "-")
		if strings.HasPrefix(segment, "_") {
			segment = "member" + segment
		}
		segments[i] = segment
	}
	return strings.Join(segments, "/")
}

func document(path, domain string, scenes []string, title, summary, source string, body json.RawMessage, tags []string) Resource {
	return Resource{
		Entry: Entry{URI: "origin://docs/2027/" + path, Title: title, Scenes: scenes, Summary: summary},
		Kind:  "doc", Domain: domain, SearchTerms: tags, MIMEType: "application/json", Body: body, Source: source,
	}
}

func reference(path string) string {
	return path + "@" + upstreamCommit
}

func readJSON(root, path string, value any) error {
	_, err := readJSONFile(root, path, value)
	return err
}

func readJSONFile(root, path string, value any) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(root, path))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return data, nil
}
