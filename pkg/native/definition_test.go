package native

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFields(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ORIGIN_MCP_ORIGIN_EXE", filepath.Join(root, "Origin64.exe"))
	dir := filepath.Join(root, "X-Functions")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	body := `<OriginStorage><XFname>foo</XFname><vars><v1><name>first</name></v1><v2><name>second</name><help><remark>test</remark></help></v2></vars></OriginStorage>`
	if err := os.WriteFile(filepath.Join(dir, "foo.OXF"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	d, e := Lookup("foo", []string{"second"})
	if e != nil || len(d.Selected) != 1 || d.Selected[0].Meaning != "test" || len(d.Names) != 0 {
		t.Fatal(d, e)
	}
	for _, name := range []string{"../foo", "foo"} {
		if _, e := Lookup(name, []string{"missing"}); e == nil {
			t.Fatal(name)
		}
	}
}
