package csvprep

import (
	"io"
	"os"
	"testing"
)

func TestExampleCSVs(t *testing.T) {
	for _, c := range []struct {
		name       string
		rows, cols int
	}{{"raman.csv", 615, 2}, {"uv-vis.csv", 1274, 4}} {
		t.Run(c.name, func(t *testing.T) {
			f, err := os.Open("../../examples/" + c.name)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			s, err := Prepare(t.Context(), f, io.Discard, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if s.Rows != c.rows || s.Cols != c.cols {
				t.Fatalf("unexpected shape %d x %d", s.Rows, s.Cols)
			}
			for _, col := range s.Columns {
				if col.Numeric != c.rows {
					t.Fatalf("%s contains %d numeric values", col.Label, col.Numeric)
				}
			}
		})
	}
}
