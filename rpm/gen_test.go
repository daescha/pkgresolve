//go:build gen

package rpm

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

var distros = []struct {
	name, image, repos, dnf string
	live                    bool
}{
	{"fedora43", "registry.fedoraproject.org/fedora:43",
		"[fedora]\nbaseurl=https://dl.fedoraproject.org/pub/fedora/linux/releases/43/Everything/x86_64/os/\n",
		"dnf --use-host-config --setopt=system_cachedir=/out/cache --setopt=cachedir=/out/cache --setopt=zchunk=False", false},
	{"ubi9", "registry.access.redhat.com/ubi9",
		"[baseos]\nbaseurl=https://cdn-ubi.redhat.com/content/public/ubi/dist/ubi9/9/x86_64/baseos/os/\n" +
			"[appstream]\nbaseurl=https://cdn-ubi.redhat.com/content/public/ubi/dist/ubi9/9/x86_64/appstream/os/\n",
		"dnf --releasever=9 --setopt=cachedir=/out/cache --setopt=keepcache=1", true},
}

var prefer = []string{"glibc-minimal-langpack", "openssl-fips-provider"}

var seedSets = []golden{
	{Name: "curl", Seeds: []string{"curl"}},
	{Name: "curl-weak", Seeds: []string{"curl"}, Weak: true, Supplemented: []string{"gawk-all-langpacks"}},
	{Name: "java-21", Seeds: []string{"java-21-openjdk-headless"}},
	{Name: "python3", Seeds: []string{"python3"}},
	{Name: "systemd", Seeds: []string{"systemd"}},
	{Name: "glibc-langpack-en", Seeds: []string{"glibc-langpack-en"}},
	{Name: "git-openssh", Seeds: []string{"git", "openssh-clients"}},
}

var row = regexp.MustCompile(`(?m)^ +(\S+) +(x86_64|noarch) +(\S+) +\S+ +[\d.]+ +\w+$`)

// TestGenerate runs dnf install --assumeno on an empty installroot in podman; writes trimmed primary.xml and picks.
func TestGenerate(t *testing.T) {
	for _, d := range distros {
		out := t.TempDir()
		var s strings.Builder
		s.WriteString("set -x; rm -f /etc/yum.repos.d/*\n")
		fmt.Fprintf(&s, "printf '%%s' '%s' | sed 's/^baseurl/gpgcheck=0\\nbaseurl/' > /etc/yum.repos.d/pinned.repo\n", d.repos)
		s.WriteString("export COLUMNS=400\n")
		for _, g := range seedSets {
			weak := "False"
			if g.Weak {
				weak = "True"
			}
			fmt.Fprintf(&s, "%s -y --installroot=/r --setopt=install_weak_deps=%s --assumeno install %s > /out/%s.txt 2>&1\n", d.dnf, weak, strings.Join(g.Seeds, " "), g.Name)
		}
		s.WriteString("cat /out/cache/*/repodata/repomd.xml | grep -o '<revision>[^<]*' > /out/revisions\n")
		cmd := exec.Command("podman", "run", "--rm", "-v", out+":/out:Z", d.image, "bash", "-c", s.String())
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("%s: %v", d.name, err)
		}
		var all []*Meta
		files, _ := filepath.Glob(filepath.Join(out, "cache", "*", "repodata", "*primary.xml.[gz]*"))
		for _, f := range files {
			all = append(all, readPrimary(t, f)...)
		}
		if len(all) == 0 {
			t.Fatalf("%s: no primary.xml under the cache", d.name)
		}
		var sets []golden
		var roots []string
		for _, g := range seedSets {
			g.Prefer = prefer
			txt, _ := os.ReadFile(filepath.Join(out, g.Name+".txt"))
			for _, m := range row.FindAllStringSubmatch(string(txt), -1) {
				if d.live {
					g.Dnf = append(g.Dnf, m[1])
				} else {
					g.Dnf = append(g.Dnf, m[1]+"-"+strings.TrimPrefix(m[3], "0:"))
				}
				roots = append(roots, m[1])
			}
			if len(g.Dnf) == 0 {
				t.Logf("%s/%s: dnf picked nothing:\n%s", d.name, g.Name, txt)
				continue
			}
			slices.Sort(g.Dnf)
			sets = append(sets, g)
			roots = append(roots, g.Seeds...)
		}
		js, _ := json.MarshalIndent(sets, "", "  ")
		dir := filepath.Join("testdata", d.name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if d.live {
			if err := os.WriteFile(filepath.Join(dir, "names.json"), append(js, '\n'), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		kept := trim(all, roots)
		var x bytes.Buffer
		x.WriteString(`<metadata xmlns:rpm="http://linux.duke.edu/metadata/rpm">` + "\n")
		enc := xml.NewEncoder(&x)
		for _, m := range kept {
			if err := enc.EncodeElement(m, xml.StartElement{Name: xml.Name{Local: "package"}}); err != nil {
				t.Fatal(err)
			}
			x.WriteString("\n")
		}
		x.WriteString("</metadata>\n")
		var z bytes.Buffer
		w, _ := gzip.NewWriterLevel(&z, gzip.BestCompression)
		w.Write(x.Bytes())
		w.Close()
		rev, _ := os.ReadFile(filepath.Join(out, "revisions"))
		for name, b := range map[string][]byte{"primary.xml.gz": z.Bytes(), "sets.json": append(js, '\n'), "SOURCES": []byte(d.image + "\n" + d.repos + string(rev))} {
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("%s: kept %d of %d packages, %d bytes", d.name, len(kept), len(all), z.Len())
	}
}

func readPrimary(t *testing.T, f string) []*Meta {
	fh, err := os.Open(f)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	var r io.Reader = fh
	switch filepath.Ext(f) {
	case ".gz":
		if r, err = gzip.NewReader(fh); err != nil {
			t.Fatal(err)
		}
	case ".zst":
		zr, err := zstd.NewReader(fh)
		if err != nil {
			t.Fatal(err)
		}
		defer zr.Close()
		r = zr
	}
	ms, err := ParsePrimary(r, "x86_64", "")
	if err != nil {
		t.Fatal(f, err)
	}
	return ms
}

// trim keeps every package reachable from roots over Requires and Recommends, rich-dep leaves and providers.
func trim(all []*Meta, roots []string) []*Meta {
	byName, prov := map[string][]*Meta{}, map[string][]string{}
	for _, m := range all {
		byName[m.Name] = append(byName[m.Name], m)
		for _, e := range append(m.Provides, self(m)) {
			prov[e.Name] = append(prov[e.Name], m.Name)
		}
		for _, f := range m.Files {
			prov[f] = append(prov[f], m.Name)
		}
	}
	var leaves func(d dep) []string
	leaves = func(d dep) []string {
		out := []string{d.name}
		for _, a := range d.args {
			out = append(out, leaves(a)...)
		}
		return out
	}
	seen, keep := map[string]bool{}, map[*Meta]bool{}
	for len(roots) > 0 {
		n := roots[0]
		roots = roots[1:]
		if seen[n] {
			continue
		}
		seen[n] = true
		roots = append(roots, prov[n]...)
		for _, m := range byName[n] {
			keep[m] = true
			for _, e := range append(m.Requires, m.Recommends...) {
				roots = append(roots, leaves(parseDep(e))...)
			}
		}
	}
	return slices.DeleteFunc(all, func(m *Meta) bool { return !keep[m] })
}
