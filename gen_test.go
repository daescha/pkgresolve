//go:build gen

package debresolve

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"pault.ag/go/debian/control"
)

const snapshot = "20261101T000000Z"

var distros = []struct{ name, image, sources string }{
	{"trixie", "docker.io/library/debian:trixie", "deb http://snapshot.debian.org/archive/debian/" + snapshot + " trixie main"},
	{"noble", "docker.io/library/ubuntu:noble", "deb https://snapshot.ubuntu.com/ubuntu/" + snapshot + " noble main universe\n" +
		"deb https://snapshot.ubuntu.com/ubuntu/" + snapshot + " noble-updates main universe"},
}

var seedSets = []golden{
	{Name: "curl", Seeds: []string{"curl"}},
	{Name: "curl-recommends", Seeds: []string{"curl"}, Recommends: true},
	{Name: "openjdk-21", Seeds: []string{"openjdk-21-jre-headless"}},
	{Name: "python3", Seeds: []string{"python3"}},
	{Name: "build-essential", Seeds: []string{"build-essential"}},
	{Name: "systemd", Seeds: []string{"systemd"}},
	{Name: "git-openssh", Seeds: []string{"git", "openssh-client"}},
}

var inst = regexp.MustCompile(`(?m)^Inst (\S+) \((\S+) `)

// TestGenerate runs apt-get -s in podman against a pinned snapshot and writes trimmed indexes and apt's picks.
func TestGenerate(t *testing.T) {
	for _, d := range distros {
		out := t.TempDir()
		var script strings.Builder
		script.WriteString("set -ex; [ -e /etc/ssl/certs/ca-certificates.crt ] || { apt-get update; apt-get install -y ca-certificates; }\n")
		fmt.Fprintf(&script, "rm -f /etc/apt/apt.conf.d/docker-gzip-indexes /etc/apt/sources.list.d/*\n")
		fmt.Fprintf(&script, "printf '%%s\\n' '%s' > /etc/apt/sources.list\n", d.sources)
		script.WriteString("apt-get -o Acquire::Check-Valid-Until=false -o Debug::Acquire::http=false update\n")
		script.WriteString("cat /var/lib/apt/lists/*_Packages > /out/Packages\n")
		script.WriteString("ess=$(awk '/^Package:/{p=$2} /^Essential: yes/{print p}' /out/Packages | sort -u)\n: > /tmp/status\n")
		for _, s := range seedSets {
			rec := "--no-install-recommends"
			if s.Recommends {
				rec = "--install-recommends"
			}
			fmt.Fprintf(&script, "apt-get -s -o Dir::State::status=/tmp/status %s install $ess %s > /out/%s.txt\n", rec, strings.Join(s.Seeds, " "), s.Name)
		}
		cmd := exec.Command("podman", "run", "--rm", "-v", out+":/out:Z", d.image, "bash", "-c", script.String())
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("%s: %v", d.name, err)
		}
		raw, err := os.ReadFile(filepath.Join(out, "Packages"))
		if err != nil {
			t.Fatal(err)
		}
		var sets []golden
		var roots []string
		for _, s := range seedSets {
			txt, err := os.ReadFile(filepath.Join(out, s.Name+".txt"))
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range inst.FindAllStringSubmatch(string(txt), -1) {
				s.Apt = append(s.Apt, m[1]+"="+m[2])
				roots = append(roots, m[1])
			}
			slices.Sort(s.Apt)
			sets = append(sets, s)
			roots = append(roots, s.Seeds...)
		}
		trimmed := trim(t, raw, roots)
		dir := filepath.Join("testdata", d.name)
		js, _ := json.MarshalIndent(sets, "", "  ")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, b := range map[string][]byte{"Packages.gz": gz(trimmed), "sets.json": append(js, '\n'), "SOURCES": []byte(d.sources + "\n")} {
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("%s: %d of %d bytes kept", d.name, len(trimmed), len(raw))
	}
}

// trim keeps Essential and every stanza reachable from roots over Depends, Recommends, alternatives and providers.
func trim(t *testing.T, raw []byte, roots []string) []byte {
	chunks := strings.Split(strings.TrimSpace(string(raw)), "\n\n")
	byName, providers := map[string][]int{}, map[string][]string{}
	pkgs := make([]control.BinaryIndex, len(chunks))
	for i, c := range chunks {
		p, err := control.ParseBinaryIndex(bufio.NewReader(strings.NewReader(c + "\n")))
		if err != nil || len(p) != 1 {
			t.Fatalf("stanza %d: %v", i, err)
		}
		pkgs[i] = p[0]
		byName[p[0].Package] = append(byName[p[0].Package], i)
		for _, r := range p[0].GetProvides().Relations {
			for _, v := range r.Possibilities {
				providers[v.Name] = append(providers[v.Name], p[0].Package)
			}
		}
	}
	seen, keep := map[string]bool{}, map[int]bool{}
	for len(roots) > 0 {
		n := roots[0]
		roots = roots[1:]
		if seen[n] {
			continue
		}
		seen[n] = true
		roots = append(roots, providers[n]...)
		for _, i := range byName[n] {
			keep[i] = true
			p := pkgs[i]
			for _, r := range append(append(p.GetPreDepends().Relations, p.GetDepends().Relations...), p.GetRecommends().Relations...) {
				for _, v := range r.Possibilities {
					roots = append(roots, v.Name)
				}
			}
		}
	}
	var b bytes.Buffer
	for i, c := range chunks {
		if keep[i] || pkgs[i].Values["Essential"] == "yes" {
			b.WriteString(c + "\n\n")
		}
	}
	return b.Bytes()
}

func gz(b []byte) []byte {
	var out bytes.Buffer
	w, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
	w.Write(b)
	w.Close()
	return out.Bytes()
}
