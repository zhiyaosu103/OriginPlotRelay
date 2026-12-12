package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"origin-mcp/pkg/csvprep"
	"origin-mcp/pkg/gate"
)

func TestCSVStageCancellationAndOwnership(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, root)
	}
	source := filepath.Join(root, "source.csv")
	if err := os.WriteFile(source, []byte("\xef\xbb\xbf# instrument\r\nX,Y\r\n1,2\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var files csvFiles
	defer files.close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var rejected *gate.Error
	if _, _, err := files.prepare(ctx, source, csvprep.Options{}, false); !errors.As(err, &rejected) || rejected.Code != "request_cancelled" {
		t.Fatalf("unexpected cancellation result: %v", err)
	}
	if paths, _ := filepath.Glob(filepath.Join(root, "origin-mcp-csv-*")); len(paths) != 0 {
		t.Fatalf("cancelled staging left temporary files: %v", paths)
	}
	first, summary, err := files.prepare(t.Context(), source, csvprep.Options{}, false)
	if err != nil || summary.Rows != 1 {
		t.Fatalf("prepare: %+v, %v", summary, err)
	}
	second, _, err := files.prepare(t.Context(), source, csvprep.Options{}, false)
	if err != nil {
		t.Fatal(err)
	}
	ready := first["path"].(string)
	if filepath.Dir(ready) != root {
		t.Fatalf("staged outside isolated temp directory: %s", ready)
	}
	claimed := strings.TrimSuffix(ready, ".ready.csv") + ".importing.csv"
	if err := os.Rename(ready, claimed); err != nil {
		t.Fatal(err)
	}
	files.close()
	if data, err := os.ReadFile(claimed); err != nil || string(data) != "X,Y\n1,2\n" {
		t.Fatalf("cleanup interfered with the claimed CSV: %q, %v", data, err)
	}
	if _, err := os.Stat(second["path"].(string)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cleanup did not remove the unclaimed CSV: %v", err)
	}
}
