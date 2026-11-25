package debresolve

import (
	"bufio"
	"slices"
	"strings"
	"testing"

	"pault.ag/go/debian/control"
)

const packages = `Package: base-files
Version: 13.8
Architecture: amd64
Essential: yes

Package: bash
Version: 5.2.37-2
Architecture: amd64
Essential: yes
Pre-Depends: libc6 (>= 2.38), libtinfo6 (>= 6)

Package: libc6
Version: 2.41-12
Architecture: amd64

Package: libc6
Version: 2.36-9
Architecture: amd64

Package: libtinfo6
Version: 6.5-2
Architecture: amd64

Package: curl
Version: 8.14.1-2
Architecture: amd64
Depends: libcurl4t64 (= 8.14.1-2), libc6:any (>= 2.34)

Package: libcurl4t64
Version: 8.14.1-2
Architecture: amd64
Depends: libssl3t64 | libssl-old, libc6 (>> 2.99)

Package: libssl3t64
Version: 3.5.1-1
Architecture: amd64

Package: java
Version: 21.0.8
Architecture: amd64
Depends: java-common, mawk | awk

Package: java-common
Version: 0.76
Architecture: all

Package: original-awk
Version: 1
Architecture: amd64
Provides: awk

Package: gawk
Version: 1
Architecture: amd64
Provides: awk

Package: libfoo1t64
Version: 2
Architecture: amd64
Provides: libfoo1 (= 2)

Package: uses-foo
Version: 1
Architecture: amd64
Depends: libfoo1 (>= 2)

Package: arm-only
Version: 1
Architecture: arm64
`

func index(t *testing.T) *Index { return indexOf(t, packages) }

func indexOf(t *testing.T, packages string) *Index {
	t.Helper()
	pkgs, err := control.ParseBinaryIndex(bufio.NewReader(strings.NewReader(packages)))
	if err != nil {
		t.Fatal(err)
	}
	return NewIndex(pkgs, "amd64")
}

func names(t *testing.T, ix *Index, seeds ...string) []string {
	t.Helper()
	got, err := ix.Resolve(seeds, false)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range got {
		out = append(out, p.Package+"="+p.Version.String())
	}
	return out
}

func TestResolveAddsEssentialAndPreDependsWithNewestVersion(t *testing.T) {
	got := names(t, index(t))
	want := []string{"base-files=13.8", "bash=5.2.37-2", "libc6=2.41-12", "libtinfo6=6.5-2"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestResolvePicksFirstSatisfiableAlternativeAndProvider(t *testing.T) {
	got := names(t, index(t), "java")
	for _, w := range []string{"java=21.0.8", "java-common=0.76", "gawk=1"} {
		if !slices.Contains(got, w) {
			t.Fatalf("got %v, missing %s", got, w)
		}
	}
	if slices.Contains(got, "original-awk=1") {
		t.Fatalf("got %v, want one awk provider", got)
	}
}

func TestResolvePrefersTheProviderWithTheHighestPriority(t *testing.T) {
	ix := indexOf(t, `Package: needs-awk
Version: 1
Architecture: amd64
Depends: awk

Package: gawk
Version: 1
Architecture: amd64
Priority: optional
Provides: awk

Package: mawk
Version: 1
Architecture: amd64
Priority: required
Provides: awk
`)
	if got, want := names(t, ix, "needs-awk"), []string{"mawk=1", "needs-awk=1"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestResolveUsesVersionedProvides(t *testing.T) {
	if got := names(t, index(t), "uses-foo"); !slices.Contains(got, "libfoo1t64=2") {
		t.Fatalf("got %v, want libfoo1t64=2", got)
	}
}

func TestResolveFailsOnUnmetVersion(t *testing.T) {
	if _, err := index(t).Resolve([]string{"curl"}, false); err == nil || !strings.Contains(err.Error(), "libc6 (>> 2.99)") {
		t.Fatalf("err = %v, want unmet libc6 (>> 2.99)", err)
	}
}

func TestResolveFailsOnUnknownOrForeignArchPackage(t *testing.T) {
	for _, seed := range []string{"nope", "arm-only"} {
		if _, err := index(t).Resolve([]string{seed}, false); err == nil {
			t.Fatalf("%s: want error", seed)
		}
	}
}

func TestIndexKeepsTheFirstEntryOfARepeatedVersion(t *testing.T) {
	ix := indexOf(t, "Package: a\nVersion: 1\nArchitecture: amd64\n\nPackage: a\nVersion: 1\nArchitecture: amd64\nDepends: missing\n")
	if got := names(t, ix, "a"); !slices.Equal(got, []string{"a=1"}) {
		t.Fatalf("got %v", got)
	}
}

func TestResolveRejectsAnEqualVersionForStrictlyNewer(t *testing.T) {
	ix := indexOf(t, "Package: a\nVersion: 1\nArchitecture: amd64\nDepends: b (>> 2)\n\nPackage: b\nVersion: 2\nArchitecture: amd64\n")
	if _, err := ix.Resolve([]string{"a"}, false); err == nil {
		t.Fatal("b=2 satisfied b (>> 2)")
	}
}

const clash = `Package: app
Version: 1
Architecture: amd64
Depends: mta

Package: exim
Version: 1
Architecture: amd64
Priority: required
Provides: mta
Conflicts: mta, postfix

Package: postfix
Version: 1
Architecture: amd64
Priority: optional
Provides: mta
Conflicts: mta

Package: legacy
Version: 2
Architecture: amd64
`

func TestResolveSkipsAProviderThatConflictsWithAPickedPackage(t *testing.T) {
	ix := indexOf(t, clash+"\nPackage: old-tools\nVersion: 1\nArchitecture: amd64\nConflicts: exim\n")
	if got, want := names(t, ix, "app", "old-tools"), []string{"app=1", "old-tools=1", "postfix=1"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestResolveSkipsACandidateThatBreaksAPickedVersion(t *testing.T) {
	ix := indexOf(t, clash+"\nPackage: exim\nVersion: 2\nArchitecture: amd64\nPriority: required\nProvides: mta\nBreaks: legacy (<< 3)\n")
	if got, want := names(t, ix, "app", "legacy"), []string{"app=1", "legacy=2", "postfix=1"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestResolveFailsWhenEveryCandidateConflicts(t *testing.T) {
	ix := indexOf(t, clash+"\nPackage: strict\nVersion: 1\nArchitecture: amd64\nConflicts: exim, postfix\n")
	if _, err := ix.Resolve([]string{"app", "strict"}, false); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("err = %v, want a conflict", err)
	}
}

func TestResolveInstallsRecommendsOnlyWhenAskedAndSkipsUnmetOnes(t *testing.T) {
	ix := indexOf(t, "Package: a\nVersion: 1\nArchitecture: amd64\nRecommends: b, gone\n\nPackage: b\nVersion: 1\nArchitecture: amd64\n")
	if got := names(t, ix, "a"); !slices.Equal(got, []string{"a=1"}) {
		t.Fatalf("without recommends got %v", got)
	}
	got, err := ix.Resolve([]string{"a"}, true)
	if err != nil || len(got) != 2 || got[1].Package != "b" {
		t.Fatalf("with recommends got %v, %v", got, err)
	}
}
