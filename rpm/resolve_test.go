package rpm

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

const primary = `<?xml version="1.0" encoding="UTF-8"?>
<metadata xmlns="http://linux.duke.edu/metadata/common" xmlns:rpm="http://linux.duke.edu/metadata/rpm">
<package type="rpm"><name>bash</name><arch>x86_64</arch><version epoch="0" ver="5.1.8" rel="9.el9"/>
 <checksum type="sha256">b1</checksum><location href="Packages/b/bash.rpm"/><size package="10"/>
 <format><rpm:provides><rpm:entry name="bash" flags="EQ" epoch="0" ver="5.1.8" rel="9.el9"/></rpm:provides>
 <rpm:requires><rpm:entry name="libc.so.6()(64bit)"/><rpm:entry name="filesystem" flags="GE" epoch="0" ver="3"/>
 <rpm:entry name="rpmlib(PayloadIsZstd)" flags="LE" epoch="0" ver="5.4.18-1"/></rpm:requires>
 <file>/usr/bin/bash</file><file>/bin/sh</file></format></package>
<package type="rpm"><name>glibc</name><arch>x86_64</arch><version epoch="0" ver="2.34" rel="1.el9"/>
 <checksum type="sha256">g1</checksum><location href="Packages/g/glibc-old.rpm"/><size package="10"/>
 <format><rpm:provides><rpm:entry name="libc.so.6()(64bit)"/></rpm:provides></format></package>
<package type="rpm"><name>glibc</name><arch>x86_64</arch><version epoch="0" ver="2.34" rel="125.el9"/>
 <checksum type="sha256">g2</checksum><location href="Packages/g/glibc.rpm"/><size package="10"/>
 <format><rpm:provides><rpm:entry name="libc.so.6()(64bit)"/></rpm:provides>
 <rpm:requires><rpm:entry name="/bin/sh"/><rpm:entry name="(glibc-langpack-en or glibc-minimal-langpack)"/>
 <rpm:entry name="(glibc-gconv-extra(x86-64) = 2.34 if redhat-rpm-config)"/></rpm:requires></format></package>
<package type="rpm"><name>glibc</name><arch>i686</arch><version epoch="0" ver="2.34" rel="999.el9"/>
 <checksum type="sha256">g3</checksum><location href="Packages/g/glibc.i686.rpm"/><size package="10"/></package>
<package type="rpm"><name>glibc-minimal-langpack</name><arch>x86_64</arch><version epoch="0" ver="2.34" rel="125.el9"/>
 <checksum type="sha256">m1</checksum><location href="Packages/g/min.rpm"/><size package="10"/></package>
<package type="rpm"><name>glibc-langpack-en</name><arch>x86_64</arch><version epoch="0" ver="2.34" rel="125.el9"/>
 <checksum type="sha256">e1</checksum><location href="Packages/g/en.rpm"/><size package="10"/></package>
<package type="rpm"><name>glibc-gconv-extra</name><arch>x86_64</arch><version epoch="0" ver="2.34" rel="125.el9"/>
 <checksum type="sha256">c1</checksum><location href="Packages/g/gconv.rpm"/><size package="10"/>
 <format><rpm:provides><rpm:entry name="glibc-gconv-extra(x86-64)" flags="EQ" epoch="0" ver="2.34" rel="125.el9"/></rpm:provides></format></package>
<package type="rpm"><name>redhat-rpm-config</name><arch>noarch</arch><version epoch="0" ver="1" rel="1"/>
 <checksum type="sha256">r1</checksum><location href="Packages/r/rrc.rpm"/><size package="10"/></package>
<package type="rpm"><name>filesystem</name><arch>x86_64</arch><version epoch="0" ver="3.16" rel="5.el9"/>
 <checksum type="sha256">f1</checksum><location href="Packages/f/fs.rpm"/><size package="10"/>
 <format><rpm:provides><rpm:entry name="filesystem" flags="EQ" epoch="0" ver="3.16" rel="5.el9"/></rpm:provides></format></package>
</metadata>`

func resolveNames(t *testing.T, seeds ...string) []string {
	t.Helper()
	pkgs, err := ParsePrimary(strings.NewReader(primary), "x86_64", "https://repo/")
	if err != nil {
		t.Fatal(err)
	}
	got, err := NewIndex(pkgs, Options{}).Resolve(seeds)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range got {
		names = append(names, p.Name+"-"+p.EVR())
	}
	return names
}

func TestResolvePicksNewestAndFollowsRichAndFileDeps(t *testing.T) {
	want := []string{"bash-0:5.1.8-9.el9", "filesystem-0:3.16-5.el9", "glibc-0:2.34-125.el9", "glibc-langpack-en-0:2.34-125.el9"}
	if got := resolveNames(t, "bash"); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestResolveConditionalDepFollowsItsTrigger(t *testing.T) {
	got := resolveNames(t, "bash", "redhat-rpm-config")
	if !slices.Contains(got, "glibc-gconv-extra-0:2.34-125.el9") {
		t.Fatalf("if-dep not pulled in: %v", got)
	}
}

func TestResolveOrPrefersAPickedAlternative(t *testing.T) {
	got := resolveNames(t, "glibc-minimal-langpack", "bash")
	if slices.Contains(got, "glibc-langpack-en-0:2.34-125.el9") {
		t.Fatalf("picked a second alternative: %v", got)
	}
}

func TestResolveUnmet(t *testing.T) {
	pkgs, _ := ParsePrimary(strings.NewReader(primary), "x86_64", "")
	if _, err := NewIndex(pkgs, Options{}).Resolve([]string{"nope"}); err == nil {
		t.Fatal("want unmet dependency error")
	}
}

const choices = `<metadata xmlns:rpm="http://linux.duke.edu/metadata/rpm">
<package><name>app</name><arch>noarch</arch><version ver="1" rel="1"/>
 <format><rpm:requires><rpm:entry name="langpack"/></rpm:requires><rpm:recommends><rpm:entry name="docs"/><rpm:entry name="gone"/></rpm:recommends></format></package>
<package><name>lp-aa</name><arch>noarch</arch><version ver="1" rel="1"/><format><rpm:provides><rpm:entry name="langpack"/></rpm:provides></format></package>
<package><name>lp-minimal</name><arch>noarch</arch><version ver="1" rel="1"/><format><rpm:provides><rpm:entry name="langpack"/></rpm:provides></format></package>
<package><name>docs</name><arch>noarch</arch><version ver="1" rel="1"/></package>
<package><name>coreutils</name><arch>noarch</arch><version ver="1" rel="1"/><format><rpm:conflicts><rpm:entry name="coreutils-single"/></rpm:conflicts></format></package>
<package><name>coreutils-single</name><arch>noarch</arch><version ver="1" rel="1"/></package>
<package><name>newtool</name><arch>noarch</arch><version ver="2" rel="1"/><format><rpm:obsoletes><rpm:entry name="oldtool" flags="LT" epoch="0" ver="2"/></rpm:obsoletes></format></package>
<package><name>oldtool</name><arch>noarch</arch><version ver="1" rel="1"/></package>
</metadata>`

func resolveChoices(t *testing.T, opt Options, seeds ...string) ([]string, error) {
	t.Helper()
	return resolveXML(t, choices, opt, seeds...)
}

func resolveXML(t *testing.T, primary string, opt Options, seeds ...string) ([]string, error) {
	t.Helper()
	pkgs, err := ParsePrimary(strings.NewReader(primary), "x86_64", "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := NewIndex(pkgs, opt).Resolve(seeds)
	var names []string
	for _, p := range got {
		names = append(names, p.Name)
	}
	return names, err
}

func TestResolvePreferAndWeak(t *testing.T) {
	got, err := resolveChoices(t, Options{}, "app")
	if err != nil || !slices.Equal(got, []string{"app", "lp-aa"}) {
		t.Fatalf("default: %v %v", got, err)
	}
	got, err = resolveChoices(t, Options{Prefer: []string{"lp-minimal"}, Weak: true}, "app")
	if err != nil || !slices.Equal(got, []string{"app", "docs", "lp-minimal"}) {
		t.Fatalf("prefer+weak: %v %v", got, err)
	}
}

func TestResolveConflictsAndObsoletes(t *testing.T) {
	if got, err := resolveChoices(t, Options{}, "coreutils", "coreutils-single"); err == nil {
		t.Fatalf("conflict not caught: %v", got)
	}
	if got, err := resolveChoices(t, Options{}, "newtool", "oldtool"); err == nil {
		t.Fatalf("obsolete not caught: %v", got)
	}
}

// rpmPkg is a primary.xml package at version 1-1 whose format holds the given rpm: elements.
func rpmPkg(name, format string) string {
	return `<package><name>` + name + `</name><arch>noarch</arch><version ver="1" rel="1"/><format>` + format + `</format></package>`
}

func requires(entries ...string) string {
	return `<rpm:requires>` + strings.Join(entries, "") + `</rpm:requires>`
}

func provides(name, flags, ver string) string {
	return `<rpm:provides><rpm:entry name="` + name + `" flags="` + flags + `" ver="` + ver + `"/></rpm:provides>`
}

func TestResolveDepEdges(t *testing.T) {
	md := `<metadata xmlns:rpm="http://linux.duke.edu/metadata/rpm">` +
		rpmPkg("dup", "") + rpmPkg("dup", requires(`<rpm:entry name="missing"/>`)) +
		rpmPkg("x", "") + rpmPkg("a", provides("x", "", "")) +
		rpmPkg("selfish", provides("virt", "", "")+`<rpm:conflicts><rpm:entry name="virt"/></rpm:conflicts>`) +
		rpmPkg("cond", requires(`<rpm:entry name="(t if trigger else y)"/>`)) + rpmPkg("t", "") + rpmPkg("trigger", "") + rpmPkg("y", "") +
		rpmPkg("lib", provides("libv", "EQ", "2")) + rpmPkg("ranged", provides("libr", "GE", "1")) +
		rpmPkg("ge", requires(`<rpm:entry name="libv" flags="GE" ver="2"/>`)) +
		rpmPkg("lt", requires(`<rpm:entry name="libv" flags="LT" ver="2"/>`)) +
		rpmPkg("gt3", requires(`<rpm:entry name="libv" flags="GE" ver="3"/>`)) +
		rpmPkg("open", requires(`<rpm:entry name="libr" flags="GE" ver="9"/>`)) +
		`</metadata>`
	for _, tc := range []struct {
		seed, want, err string
	}{
		{"dup", "dup", ""},
		{"x", "x", ""},
		{"selfish", "selfish", ""},
		{"cond", "cond y", ""},
		{"ge", "ge lib", ""},
		{"open", "open ranged", ""},
		{"lt", "", "unmet dependency libv"},
		{"gt3", "", "unmet dependency libv"},
		{"nope", "", "unmet dependency nope"},
	} {
		got, err := resolveXML(t, md, Options{}, tc.seed)
		if strings.Join(got, " ") != tc.want || tc.err == "" && err != nil || tc.err != "" && (err == nil || err.Error() != tc.err) {
			t.Errorf("%s: got %v, %v; want %q, %q", tc.seed, got, err, tc.want, tc.err)
		}
	}
}

func TestParseDepRichForms(t *testing.T) {
	for in, want := range map[string]string{
		"((a or b) and c)": "((a or b) and c)",
		"(a)":              "a",
		"(a or b":          "(a or b)",
		"(b or a >":        "(b or a or >)",
	} {
		if got := parseDep(Entry{Name: in}).String(); got != want {
			t.Errorf("parseDep(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolveReportsAGuessedProviderOnce(t *testing.T) {
	var seen []string
	opt := Options{Choice: func(dep, picked string, n int) { seen = append(seen, dep+">"+picked+":"+strconv.Itoa(n)) }}
	if _, err := resolveChoices(t, opt, "app"); err != nil || !slices.Equal(seen, []string{"langpack>lp-aa:2"}) {
		t.Fatalf("seen %v, %v", seen, err)
	}
}

func TestResolvePrefersAProviderAPickedPackageRecommends(t *testing.T) {
	md := strings.Replace(choices, "</metadata>", rpmPkg("hint", `<rpm:recommends><rpm:entry name="lp-minimal"/></rpm:recommends>`)+"</metadata>", 1)
	got, err := resolveXML(t, md, Options{}, "hint", "app")
	if err != nil || !slices.Equal(got, []string{"app", "hint", "lp-minimal"}) {
		t.Fatalf("got %v, %v", got, err)
	}
}
