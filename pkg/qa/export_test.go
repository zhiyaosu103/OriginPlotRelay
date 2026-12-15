package qa

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyExport(t *testing.T) {
	for _, c := range []struct {
		ext, body string
		ok        bool
	}{
		{".svg", `<svg xmlns="http://www.w3.org/2000/svg"><path/></svg>`, true},
		{".SVG", `<svg xmlns="http://www.w3.org/2000/svg"/><html/>`, false},
		{".svg", "<html/>", false},
		{".opju", "CPYUA", false},
		{".opju", strings.Repeat("0", 90), false},
		{".opju", "CPYUA" + strings.Repeat("0", 90), true},
	} {
		path := filepath.Join(t.TempDir(), "result"+c.ext)
		if err := os.WriteFile(path, []byte(c.body), 0600); err != nil {
			t.Fatal(err)
		}
		report, err := ExportReport(path)
		if (err == nil) != c.ok || c.ok && (len(report.SHA256) != 64 || report.SizeBytes != len(c.body)) {
			t.Fatal(c.ext, report, err)
		}
	}
}
