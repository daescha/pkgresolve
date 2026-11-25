package rpm

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"testing"
)

// TestLiveUBI9 resolves against the moving public UBI 9 repos, so it compares names only and runs on request.
func TestLiveUBI9(t *testing.T) {
	if os.Getenv("PKGRESOLVE_NETWORK") != "1" {
		t.Skip("set PKGRESOLVE_NETWORK=1 to resolve against the live UBI 9 repos")
	}
	var pkgs []*Meta
	for _, r := range []string{"baseos", "appstream"} {
		got, err := Fetch(context.Background(), http.DefaultClient, nil, "https://cdn-ubi.redhat.com/content/public/ubi/dist/ubi9/9/x86_64/"+r+"/os/", "x86_64")
		if err != nil {
			t.Fatal(err)
		}
		pkgs = append(pkgs, got...)
	}
	raw, err := os.ReadFile("testdata/ubi9/names.json")
	if err != nil {
		t.Fatal(err)
	}
	var sets []golden
	if err := json.Unmarshal(raw, &sets); err != nil {
		t.Fatal(err)
	}
	for _, s := range sets {
		t.Run(s.Name, func(t *testing.T) {
			got, err := NewIndex(pkgs, Options{Weak: s.Weak, Prefer: s.Prefer}).Resolve(s.Seeds)
			if err != nil {
				t.Fatal(err)
			}
			var have []string
			for _, p := range got {
				have = append(have, p.Name)
			}
			extra := slices.DeleteFunc(slices.Clone(have), func(x string) bool { return slices.Contains(s.Dnf, x) })
			missing := slices.DeleteFunc(slices.Clone(s.Dnf), func(x string) bool { return slices.Contains(have, x) || slices.Contains(s.Supplemented, x) })
			if len(extra)+len(missing) > 0 {
				t.Errorf("vs dnf: extra %v, missing %v", extra, missing)
			}
		})
	}
}
