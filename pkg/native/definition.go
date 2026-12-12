package native

import (
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Field struct {
	Name    string `xml:"name" json:"name"`
	Type    string `xml:"type" json:"type"`
	Default string `xml:"valdata" json:"declared,omitempty"`
	Choices string `xml:"comboString" json:"choices,omitempty"`
	Label   string `xml:"helpc>description" json:"label,omitempty"`
	Meaning string `xml:"helpc>remark" json:"meaning,omitempty"`
	English string `xml:"help>remark" json:"-"`
}
type Definition struct {
	Name     string   `xml:"XFname" json:"name"`
	LT       string   `xml:"UsageCtxt>LabTalk" json:"labtalk_flag"`
	Digest   string   `xml:"-" json:"sha256"`
	Names    []string `xml:"-" json:"parameters,omitempty"`
	Selected []Field  `xml:"-" json:"selected,omitempty"`
}

var Identifier = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_]{0,63}$")

func Lookup(name string, fields []string) (Definition, error) {
	var d Definition
	if !Identifier.MatchString(name) || len(fields) > 16 {
		return d, errors.New("expected one X-Function name and up to 16 fields")
	}
	exe := os.Getenv("ORIGIN_MCP_ORIGIN_EXE")
	if exe == "" {
		return d, errors.New("set ORIGIN_MCP_ORIGIN_EXE for local X-Function discovery")
	}
	root := filepath.Join(filepath.Dir(exe), "X-Functions")
	var path string
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.Type().IsRegular() && strings.EqualFold(e.Name(), name+".oxf") {
			if path != "" {
				return errors.New("ambiguous X-Function name")
			}
			path = p
		}
		return nil
	})
	if err != nil || path == "" {
		return d, errors.New("no unique installed X-Function definition")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return d, err
	}
	var doc struct {
		Name string `xml:"XFname"`
		LT   string `xml:"UsageCtxt>LabTalk"`
		Vars struct {
			Items []Field `xml:",any"`
		} `xml:"vars"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil || !strings.EqualFold(doc.Name, name) {
		return d, errors.New("invalid native definition")
	}
	d.Name, d.LT, d.Digest = doc.Name, doc.LT, fmt.Sprintf("%x", sha256.Sum256(data))
	byName := map[string]Field{}
	for _, f := range doc.Vars.Items {
		if _, exists := byName[f.Name]; exists || f.Name == "" {
			return Definition{}, errors.New("ambiguous native field")
		}
		if f.Meaning == "" {
			f.Meaning = f.English
		}
		for _, v := range []*string{&f.Meaning, &f.Choices, &f.Default, &f.Label} {
			r := []rune(strings.TrimSpace(*v))
			if len(r) > 240 {
				r = append(r[:240], '…')
			}
			*v = string(r)
		}
		byName[f.Name] = f
		if len(fields) == 0 {
			d.Names = append(d.Names, f.Name)
		}
	}
	for _, k := range fields {
		f, ok := byName[k]
		if !ok {
			return Definition{}, fmt.Errorf("unknown field %q", k)
		}
		d.Selected = append(d.Selected, f)
	}
	return d, nil
}
