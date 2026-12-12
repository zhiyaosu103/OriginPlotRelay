package gate

import (
	"archive/zip"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"
)

const maxExpandedWorkbookBytes = 256 << 20

func (g *Gate) checkExcel(args map[string]any) error {
	path, err := g.File(args["path"].(string), false, false)
	if err != nil {
		return err
	}
	switch sheet := args["excel_sheet"].(type) {
	case nil:
		args["excel_sheet"] = 0
	case string:
		if strings.TrimSpace(sheet) == "" || len(utf16.Encode([]rune(sheet))) > 31 ||
			strings.ContainsAny(sheet, "[]:*?/\\") || strings.IndexFunc(sheet, unicode.IsControl) >= 0 {
			return contractError("", "excel_sheet must be an Excel worksheet name or a zero-based index")
		}
	default:
		n, ok := number(sheet)
		if !ok || n < 0 || n != math.Trunc(n) || n > math.MaxInt32 {
			return contractError("", "excel_sheet must be an Excel worksheet name or a zero-based index")
		}
		args["excel_sheet"] = int(n)
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".xlsx":
		if err := checkExcelArchive(path); err != nil {
			return err
		}
	case ".xls":
		file, err := os.Open(path)
		if err != nil {
			return excelFileError()
		}
		defer file.Close()
		var signature [8]byte
		if _, err := io.ReadFull(file, signature[:]); err != nil || string(signature[:]) != "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1" {
			return excelFileError()
		}
	default:
		return contractError("", "the Excel contract requires an .xlsx or .xls workbook")
	}
	args["path"] = path
	return nil
}

func excelFileError() *Error {
	return Reject("excel_invalid_file", "The file is not a readable Excel workbook container.", "", false,
		"supply a valid local .xlsx or .xls workbook")
}

func checkExcelArchive(path string) error {
	container, err := zip.OpenReader(path)
	if err != nil {
		return excelFileError()
	}
	defer container.Close()
	var total uint64
	var workbook, contentTypes bool
	for _, member := range container.File {
		if member.Flags&1 != 0 {
			return excelFileError()
		}
		if member.UncompressedSize64 > maxExpandedWorkbookBytes-total {
			return tooLarge("Excel workbook exceeds the 256 MiB expanded size limit.")
		}
		total += member.UncompressedSize64
		switch member.Name {
		case "xl/workbook.xml":
			workbook = true
		case "[Content_Types].xml":
			contentTypes = true
		}
	}
	if !workbook || !contentTypes {
		return excelFileError()
	}
	return nil
}
