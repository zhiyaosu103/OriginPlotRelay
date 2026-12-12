package catalogmcp

import (
	catalogdata "origin-mcp/catalog/data"
	"origin-mcp/pkg/catalog"
	"testing"
)

func TestRoutedLookup(t *testing.T) {
	db, err := catalogdata.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a, err := routes(t.Context(), db, "plot", catalog.Filters{Limit: 50})
	if err != nil || len(a) < 2 {
		t.Fatal(err, len(a))
	}
	for i, v := range a {
		if execution(v.URI).Status == "reference_only" {
			t.Fatal(v.URI)
		}
		b, err := routes(t.Context(), db, "plot", catalog.Filters{Limit: 1, Offset: i})
		if err != nil || len(b) != 1 || b[0].URI != v.URI {
			t.Fatal(i, err)
		}
	}
}
