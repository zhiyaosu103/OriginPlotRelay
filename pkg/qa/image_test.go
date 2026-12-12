package qa

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestInspectAndCrop(t *testing.T) {
	picture := image.NewRGBA(image.Rect(0, 0, 800, 400))
	draw.Draw(picture, picture.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	path := filepath.Join(t.TempDir(), "plot.png")
	write := func() {
		t.Helper()
		var data bytes.Buffer
		if err := png.Encode(&data, picture); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	blank, err := Inspect(path)
	if err != nil || !slices.Contains(blank.Warnings, "blank_or_extremely_sparse") {
		t.Fatalf("blank image: %+v, %v", blank.Report, err)
	}
	draw.Draw(picture, image.Rect(350, 170, 450, 230), image.NewUniform(color.Black), image.Point{}, draw.Src)
	write()
	result, err := Inspect(path)
	if err != nil || !slices.Contains(result.Warnings, "monochrome_check_expected_color_or_surface") || !slices.Contains(result.Warnings, "large_margins_or_small_content") || result.SHA256 == blank.SHA256 {
		t.Fatalf("small content image: %+v, %v", result.Report, err)
	}
	thumbnail, err := result.Preview(128, true)
	if err != nil {
		t.Fatal(err)
	}
	config, err := png.DecodeConfig(bytes.NewReader(thumbnail))
	if err != nil || config.Width >= 128 || config.Height >= 128 || config.Width <= 100 {
		t.Fatalf("wrong thumbnail dimensions: %+v, %v", config, err)
	}
}
