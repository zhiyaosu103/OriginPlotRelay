package gate

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestExcelArchivePreflight(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries []zip.FileHeader
		code    string
	}{
		{"workbook", []zip.FileHeader{{Name: "[Content_Types].xml"}, {Name: "xl/workbook.xml"}}, ""},
		{"generic zip", []zip.FileHeader{{Name: "notes.txt"}}, "excel_invalid_file"},
		{"encrypted entry", []zip.FileHeader{{Name: "[Content_Types].xml"}, {Name: "xl/workbook.xml", Flags: 1}}, "excel_invalid_file"},
		{"oversized expansion", []zip.FileHeader{{Name: "[Content_Types].xml"},
			{Name: "xl/workbook.xml"}, {Name: "xl/worksheets/sheet1.xml", UncompressedSize64: maxExpandedWorkbookBytes + 1}}, "size_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "input.xlsx")
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			archive := zip.NewWriter(file)
			for _, header := range tc.entries {
				if _, err := archive.CreateRaw(&header); err != nil {
					t.Fatal(err)
				}
			}
			if err := errors.Join(archive.Close(), file.Close()); err != nil {
				t.Fatal(err)
			}
			err = checkExcelArchive(path)
			if tc.code == "" && err == nil {
				return
			}
			var rejected *Error
			if !errors.As(err, &rejected) || rejected.Code != tc.code {
				t.Fatalf("wanted code %q, got %v", tc.code, err)
			}
		})
	}
}
