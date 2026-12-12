package catalog_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	catalogdata "origin-mcp/catalog/data"
	"origin-mcp/pkg/catalog"
)

type queryCase struct {
	Query string
	Kind  string
	URI   string
}

func queries(t testing.TB) []queryCase {
	t.Helper()
	data, err := os.ReadFile("testdata/queries.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []queryCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 30 {
		t.Fatalf("query set contains only %d cases", len(cases))
	}
	return cases
}

func openBundled(t testing.TB) *catalog.Catalog {
	t.Helper()
	db, err := catalogdata.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func TestRecall(t *testing.T) {
	db := openBundled(t)
	cases := queries(t)
	hits := 0
	for _, item := range cases {
		matches, err := db.Lookup(t.Context(), item.Query, catalog.Filters{Kind: item.Kind, Limit: 3, ClientVersion: 10400131})
		if err != nil {
			t.Fatal(err)
		}
		if slicesContain(matches, item.URI) {
			hits++
		} else {
			t.Logf("miss %q expected %s got %v", item.Query, item.URI, matches)
		}
	}
	t.Logf("Top-3 recall %d/%d (%.2f%%)", hits, len(cases), float64(hits)*100/float64(len(cases)))
	if hits*100 < len(cases)*95 {
		t.Errorf("Top-3 recall below 95%%")
	}
}

func slicesContain(entries []catalog.Entry, uri string) bool {
	for _, entry := range entries {
		if entry.URI == uri {
			return true
		}
	}
	return false
}

func TestStructuredLookup(t *testing.T) {
	db := openBundled(t)
	const uri = "origin://contracts/plot/plot_dual_y"
	filter := catalog.Filters{Kind: "contract", Domain: "plot", Scene: "plot", PlotFamily: "dual_y", ClientVersion: 10400131}
	for _, query := range []string{uri, "双Ｙ轴", "\" dual-y * : NOT ("} {
		matches, err := db.Lookup(t.Context(), query, filter)
		if err != nil || len(matches) != 1 || matches[0].URI != uri {
			t.Fatalf("%q: %v, %v", query, matches, err)
		}
	}
	for _, filter := range []catalog.Filters{{Kind: "doc"}, {Domain: "data"}, {Scene: "core"}, {PlotFamily: "box"}, {Offset: 1}, {MinVersion: 10400131}} {
		matches, err := db.Lookup(t.Context(), uri, filter)
		if err != nil || len(matches) != 0 {
			t.Fatalf("%+v: %v, %v", filter, matches, err)
		}
	}
	matches, err := db.Lookup(t.Context(), "Origin://contracts/plot/plot_dual_y", catalog.Filters{})
	if err != nil || len(matches) != 0 {
		t.Fatalf("noncanonical URI returned a fuzzy match: %v, %v", matches, err)
	}
	const globalStyle = "origin://styles/2027/global"
	matches, err = db.Lookup(t.Context(), globalStyle, catalog.Filters{ClientVersion: 10400130})
	if err != nil || len(matches) != 0 {
		t.Fatalf("future resource returned: %v, %v", matches, err)
	}
	matches, err = db.Lookup(t.Context(), globalStyle, catalog.Filters{ClientVersion: 10400131, MinVersion: 10400131})
	if err != nil || len(matches) != 1 {
		t.Fatalf("compatible resource missing: %v, %v", matches, err)
	}
}

func TestBuildDeterministic(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "catalog #1.sqlite"), filepath.Join(dir, "catalog #2.sqlite")
	for _, path := range []string{first, second} {
		if err := catalog.BuildFromSources(t.Context(), "../..", path); err != nil {
			t.Fatal(err)
		}
	}
	a, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	artifact, err := os.ReadFile("../../catalog/data/origin-2027.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) || string(a) != string(artifact) {
		t.Fatal("catalog differs across offline builds and the bundled artifact")
	}
	db, err := catalog.Open(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Read(t.Context(), "origin://contracts/plot/plot_dual_y"); err != nil {
		t.Fatal(err)
	}
}

func TestAllSourceResourcesPresent(t *testing.T) {
	db := openBundled(t)
	resources, _, err := catalog.ReadSources("../..")
	if err != nil {
		t.Fatal(err)
	}
	contracts := 0
	for _, source := range resources {
		resource, err := db.Read(t.Context(), source.URI)
		if err != nil {
			t.Fatalf("%s: %v", source.URI, err)
		}
		if resource.Kind == "contract" {
			contracts++
			if !strings.Contains(string(resource.Body), `"input_schema"`) {
				t.Fatalf("%s: missing input schema", source.URI)
			}
		}
	}
	t.Logf("%d resources including all %d registered upstream contracts", len(resources), contracts)
}

func TestLookupCacheIsolation(t *testing.T) {
	db := openBundled(t)
	query := queries(t)[0].Query
	first, err := db.Lookup(t.Context(), query, catalog.Filters{})
	if err != nil || len(first) == 0 {
		t.Fatal(err)
	}
	first[0].Summary = "modified"
	first[0].Scenes[0] = "modified"
	again, err := db.Lookup(t.Context(), query, catalog.Filters{})
	if err != nil || again[0].Summary == "modified" || again[0].Scenes[0] == "modified" {
		t.Fatal("cached result mutated")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := db.Lookup(ctx, query, catalog.Filters{}); err == nil {
		t.Fatal("ignored cancellation")
	}
}
