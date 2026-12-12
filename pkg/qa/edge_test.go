package qa

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestClippingRisk(t *testing.T) {
	for _, y := range []int{95, 100} {
		im := image.NewRGBA(image.Rect(0, 0, 100, 100))
		draw.Draw(im, image.Rect(30, 10, 70, y), image.NewUniform(color.Black), image.Point{}, draw.Src)
		path := filepath.Join(t.TempDir(), "test.png")
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err = png.Encode(f, im); err != nil {
			t.Fatal(err)
		}
		f.Close()
		p, err := Inspect(path)
		if err != nil || slices.Contains(p.Warnings, "edge_contact_check_clipping") != (y == 100) {
			t.Fatal(p.Warnings, err)
		}
	}
}
