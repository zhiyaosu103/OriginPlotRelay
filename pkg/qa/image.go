package qa

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"math"
	"os"
)

const maxBytes = 16 << 20
const maxPixels = 16_000_000

type Report struct {
	Format            string   `json:"format"`
	Width             int      `json:"width,omitempty"`
	Height            int      `json:"height,omitempty"`
	SizeBytes         int      `json:"size_bytes"`
	SHA256            string   `json:"sha256"`
	DPI               int      `json:"dpi,omitempty"`
	ChromaticFraction float64  `json:"chromatic_fraction,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
}

type Picture struct {
	Report
	source image.Image
	box    image.Rectangle
}

func Inspect(path string) (Picture, error) {
	f, err := os.Open(path)
	if err != nil {
		return Picture{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return Picture{}, err
	}
	if len(raw) > maxBytes {
		return Picture{}, errors.New("image exceeds 16 MiB")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return Picture{}, err
	}
	if config.Width < 1 || config.Height < 1 || config.Width > maxPixels/config.Height {
		return Picture{}, errors.New("invalid image dimensions or pixel limit exceeded")
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return Picture{}, err
	}
	hash := sha256.Sum256(raw)
	report := Report{Format: format, Width: config.Width, Height: config.Height, SizeBytes: len(raw),
		SHA256: hex.EncodeToString(hash[:]), DPI: pngDPI(raw)}
	box, chromatic := foreground(src)
	report.ChromaticFraction = float64(chromatic) / float64(config.Width*config.Height)
	if report.ChromaticFraction < 0.0001 && !box.Empty() {
		report.Warnings = append(report.Warnings, "monochrome_check_expected_color_or_surface")
	}
	switch {
	case box.Empty():
		report.Warnings = append(report.Warnings, "blank_or_extremely_sparse")
	case box.Dx()*box.Dy()*3 < config.Width*config.Height:
		report.Warnings = append(report.Warnings, "large_margins_or_small_content")
	}
	if !box.Empty() && (box.Min.X == 0 || box.Min.Y == 0 || box.Max.X == config.Width || box.Max.Y == config.Height) {
		report.Warnings = append(report.Warnings, "edge_contact_check_clipping")
	}
	if min(config.Width, config.Height) < 300 {
		report.Warnings = append(report.Warnings, "low_pixel_dimensions")
	}
	return Picture{Report: report, source: src, box: box}, nil
}

func (p Picture) Preview(maxSide int, crop bool) ([]byte, error) {
	if maxSide < 64 || maxSide > 800 {
		return nil, errors.New("preview max_side must be 64–800")
	}
	bounds := p.source.Bounds()
	if crop && !p.box.Empty() {
		bounds = p.box.Inset(-max(2, min(bounds.Dx(), bounds.Dy())/40)).Intersect(bounds)
	}
	factor := math.Min(1, float64(maxSide)/float64(max(bounds.Dx(), bounds.Dy())))
	w := max(1, int(math.Round(float64(bounds.Dx())*factor)))
	h := max(1, int(math.Round(float64(bounds.Dy())*factor)))
	thumbnail := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			pixel := p.source.At(bounds.Min.X+x*bounds.Dx()/w, bounds.Min.Y+y*bounds.Dy()/h)
			thumbnail.Set(x, y, pixel)
		}
	}
	var content bytes.Buffer
	err := png.Encode(&content, thumbnail)
	return content.Bytes(), err
}

func foreground(src image.Image) (image.Rectangle, int) {
	chromatic := 0
	bounds := src.Bounds()
	box := image.Rectangle{}
	// The background test handles both transparent and white exports.
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			pixel := color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
			if pixel.A > 32 && min(pixel.R, pixel.G, pixel.B) < 235 {
				if max(pixel.R, pixel.G, pixel.B)-min(pixel.R, pixel.G, pixel.B) > 24 {
					chromatic++
				}
				box = box.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return box, chromatic
}

func pngDPI(data []byte) int {
	if !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		return 0
	}
	for data = data[8:]; len(data) >= 12; {
		size := int(binary.BigEndian.Uint32(data))
		if size < 0 || size > len(data)-12 {
			break
		}
		chunk := string(data[4:8])
		if chunk == "pHYs" && size == 9 && data[16] == 1 {
			return int(math.Round(float64(binary.BigEndian.Uint32(data[8:])) * .0254))
		}
		if chunk == "IDAT" {
			break
		}
		data = data[12+size:]
	}
	return 0
}
