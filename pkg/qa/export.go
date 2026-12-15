package qa

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ExportReport reads the published file independently of the Bridge receipt.
func ExportReport(path string) (Report, error) {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".png" {
		pic, err := Inspect(path)
		if err == nil && pic.Format != "png" {
			return Report{}, errors.New("unexpected raster format")
		}
		return pic.Report, err
	}
	f, err := os.Open(path)
	if err != nil {
		return Report{}, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return Report{}, err
	}
	h := sha256.New()
	r := io.TeeReader(io.LimitReader(f, stat.Size()+1), h)
	switch ext {
	case ".svg":
		if stat.Size() > 32<<20 {
			return Report{}, errors.New("oversize SVG")
		}
		var svg struct {
			XMLName xml.Name `xml:"http://www.w3.org/2000/svg svg"`
		}
		decoder := xml.NewDecoder(r)
		if err := decoder.Decode(&svg); err != nil {
			return Report{}, err
		}
		for {
			token, err := decoder.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return Report{}, err
			}
			if data, ok := token.(xml.CharData); !ok || strings.TrimSpace(string(data)) != "" {
				return Report{}, errors.New("unexpected data after SVG")
			}
		}
	case ".opju":
		var magic [5]byte
		if _, err := io.ReadFull(r, magic[:]); err != nil || string(magic[:]) != "CPYUA" || stat.Size() < 64 {
			return Report{}, errors.New("invalid OPJU header")
		}
		if n, err := io.Copy(io.Discard, r); err != nil || n+5 != stat.Size() {
			return Report{}, errors.New("incomplete OPJU read")
		}
	default:
		return Report{}, errors.New("unsupported output format")
	}
	return Report{Format: ext[1:], SizeBytes: int(stat.Size()), SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}
