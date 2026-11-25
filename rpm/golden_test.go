package rpm

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type golden struct {
	Name  string   `json:"name"`
	Seeds []string `json:"seeds"`
	Weak  bool     `json:"weak,omitempty"`
	// Prefer settles provider choices that libsolv makes by heuristics this resolver does not model.
	Prefer []string `json:"prefer,omitempty"`
	// Supplemented lists dnf picks pulled in only by Supplements, which Resolve does not follow.
	Supplemented []string `json:"supplemented,omitempty"`
	Dnf          []string `json:"dnf"`
}

func TestGoldenAgainstDnf(t *testing.T) {
	files, _ := filepath.Glob("testdata/*/sets.json")
	if len(files) == 0 {
		t.Skip("no golden data; run go test -tags gen -run TestGenerate")
	}
	for _, f := range files {
		dir := filepath.Dir(f)
		fh, err := os.Open(filepath.Join(dir, "primary.xml.gz"))
		if err != nil {
			t.Fatal(err)
		}
		zr, err := gzip.NewReader(fh)
		if err != nil {
			t.Fatal(err)
		}
		pkgs, err := ParsePrimary(zr, "x86_64", "")
		fh.Close()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(f)
		var sets []golden
		if err := json.Unmarshal(raw, &sets); err != nil {
			t.Fatal(err)
		}
		for _, s := range sets {
			t.Run(filepath.Base(dir)+"/"+s.Name, func(t *testing.T) {
				got, err := NewIndex(pkgs, Options{Weak: s.Weak, Prefer: s.Prefer}).Resolve(s.Seeds)
				if err != nil {
					t.Fatal(err)
				}
				var have []string
				for _, p := range got {
					have = append(have, p.Name+"-"+strings.TrimPrefix(p.EVR(), "0:"))
				}
				extra := slices.DeleteFunc(slices.Clone(have), func(x string) bool { return slices.Contains(s.Dnf, x) })
				missing := slices.DeleteFunc(slices.Clone(s.Dnf), func(x string) bool { return slices.Contains(have, x) || slices.Contains(s.Supplemented, x) })
				if len(extra)+len(missing) > 0 {
					t.Errorf("vs dnf: extra %v, missing %v", extra, missing)
				}
			})
		}
	}
}
