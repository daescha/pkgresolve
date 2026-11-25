package debresolve

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"pault.ag/go/debian/control"
)

type golden struct {
	Name       string   `json:"name"`
	Seeds      []string `json:"seeds"`
	Recommends bool     `json:"recommends,omitempty"`
	Apt        []string `json:"apt"`
}

func TestGoldenAgainstApt(t *testing.T) {
	dirs, _ := filepath.Glob("testdata/*/sets.json")
	if len(dirs) == 0 {
		t.Skip("no golden data; run go test -tags gen -run TestGenerate")
	}
	for _, f := range dirs {
		dir := filepath.Dir(f)
		fh, err := os.Open(filepath.Join(dir, "Packages.gz"))
		if err != nil {
			t.Fatal(err)
		}
		zr, err := gzip.NewReader(fh)
		if err != nil {
			t.Fatal(err)
		}
		pkgs, err := control.ParseBinaryIndex(bufio.NewReader(zr))
		fh.Close()
		if err != nil {
			t.Fatal(err)
		}
		ix := NewIndex(pkgs, "amd64")
		raw, _ := os.ReadFile(f)
		var sets []golden
		if err := json.Unmarshal(raw, &sets); err != nil {
			t.Fatal(err)
		}
		for _, s := range sets {
			t.Run(filepath.Base(dir)+"/"+s.Name, func(t *testing.T) {
				got, err := ix.Resolve(s.Seeds, s.Recommends)
				if err != nil {
					t.Fatal(err)
				}
				var have []string
				for _, p := range got {
					have = append(have, p.Package+"="+p.Version.String())
				}
				extra, missing := diff(have, s.Apt), diff(s.Apt, have)
				if len(extra)+len(missing) > 0 {
					t.Errorf("vs apt: extra %v, missing %v", extra, missing)
				}
			})
		}
	}
}

func diff(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}
