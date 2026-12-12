package compiler

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMatrixFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "matrix.csv")
	for _, tc := range []struct {
		data     string
		mask, ok bool
	}{{"1,2\r\n3,4\r\n", false, true}, {"1,2\n3", false, false}, {"NaN,1", false, false}, {"1,", false, false}, {"1,", true, true}} {
		if err := os.WriteFile(p, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		raw := []byte(fmt.Sprintf(`{"steps":[{"id":"f","op":"file","args":{"path":%q}},{"id":"m","op":"matrix","args":{"source":"$f.ref","sha256":"%x","allow_missing":%t}}]}`, p, sha256.Sum256([]byte(tc.data)), tc.mask))
		plan, err := Compile(raw, testPolicy())
		if tc.ok != (err == nil) || tc.ok && !plan.MatrixJSON {
			t.Fatal(tc, err)
		}
		if err = os.WriteFile(p, []byte("7"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = Compile(raw, testPolicy()); err == nil {
			t.Fatal("changed input accepted")
		}
	}
}
