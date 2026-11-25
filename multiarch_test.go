package debresolve

import (
	"bufio"
	"slices"
	"strings"
	"testing"

	"pault.ag/go/debian/control"
)

const multi = `Package: libc6
Version: 2.41-12
Architecture: amd64
Multi-Arch: same

Package: libc6
Version: 2.41-12
Architecture: i386
Multi-Arch: same

Package: libold
Version: 1
Architecture: amd64
Multi-Arch: same

Package: libold
Version: 2
Architecture: i386
Multi-Arch: same

Package: hello
Version: 1
Architecture: i386
Depends: libc6

Package: tool
Version: 1
Architecture: amd64
Multi-Arch: foreign
Provides: toolish

Package: tool
Version: 1
Architecture: i386
Multi-Arch: foreign

Package: plain
Version: 1
Architecture: amd64

Package: python3
Version: 3.13
Architecture: amd64
Multi-Arch: allowed

Package: docs
Version: 1
Architecture: all
Depends: plain
`

func keys(t *testing.T, ix *Index, seeds ...string) []string {
	t.Helper()
	got, err := ix.Resolve(seeds, false)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range got {
		out = append(out, ix.Key(p))
	}
	return out
}

func multiIndex(t *testing.T, extra string) *Index {
	t.Helper()
	pkgs, err := control.ParseBinaryIndex(bufio.NewReader(strings.NewReader(multi + extra)))
	if err != nil {
		t.Fatal(err)
	}
	return NewIndex(pkgs, "amd64", "i386")
}

func TestMultiArchResolvesDependsOnTheDependentsArchitecture(t *testing.T) {
	if got, want := keys(t, multiIndex(t, ""), "hello:i386"), []string{"hello:i386", "libc6:i386"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestMultiArchSameInstallsOneInstancePerArchAtOneVersion(t *testing.T) {
	ix := multiIndex(t, "")
	if got, want := keys(t, ix, "libc6", "libc6:i386"), []string{"libc6:amd64", "libc6:i386"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, err := ix.Resolve([]string{"libold", "libold:i386"}, false); err == nil {
		t.Fatal("Multi-Arch: same instances at different versions resolved")
	}
}

func TestMultiArchForeignSatisfiesEveryArchitecture(t *testing.T) {
	ix := multiIndex(t, "\nPackage: needs\nVersion: 1\nArchitecture: i386\nDepends: tool, toolish\n")
	if got, want := keys(t, ix, "tool", "needs:i386"), []string{"needs:i386", "tool:amd64"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, err := ix.Resolve([]string{"tool", "tool:i386"}, false); err == nil {
		t.Fatal("two architectures of a package without Multi-Arch: same resolved")
	}
}

func TestMultiArchQualifiers(t *testing.T) {
	for _, tc := range []struct {
		dep  string
		want []string
	}{
		{"python3:any", []string{"python3:amd64"}},
		{"plain:native", []string{"plain:amd64"}},
		{"plain:amd64", []string{"plain:amd64"}},
		{"plain", nil},
		{"plain:any", nil},
	} {
		ix := multiIndex(t, "\nPackage: dep\nVersion: 1\nArchitecture: i386\nDepends: "+tc.dep+"\n")
		got, err := ix.Resolve([]string{"dep:i386"}, false)
		if tc.want == nil {
			if err == nil {
				t.Errorf("%s: want error, got %d packages", tc.dep, len(got))
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.dep, err)
			continue
		}
		if k := ix.Key(got[1]); got[0].Package != "dep" || k != tc.want[0] {
			t.Errorf("%s: got %s", tc.dep, k)
		}
	}
}

func TestMultiArchAllPackagesResolveAsNative(t *testing.T) {
	if got, want := keys(t, multiIndex(t, ""), "docs"), []string{"docs:amd64", "plain:amd64"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestSingleArchIndexIgnoresForeignPackages(t *testing.T) {
	pkgs, _ := control.ParseBinaryIndex(bufio.NewReader(strings.NewReader(multi)))
	if _, err := NewIndex(pkgs, "amd64").Resolve([]string{"hello:i386"}, false); err == nil {
		t.Fatal("foreign seed resolved on a native-only index")
	}
}
