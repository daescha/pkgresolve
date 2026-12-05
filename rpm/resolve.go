// Package rpm resolves RPM package sets and their dependency closures from repodata.
package rpm

import (
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	version "github.com/knqyf263/go-rpm-version"
)

// Entry is a package name or capability with its comparison flags and epoch, version and release.
type Entry struct {
	Name  string `xml:"name,attr"`
	Flags string `xml:"flags,attr"`
	Epoch string `xml:"epoch,attr"`
	Ver   string `xml:"ver,attr"`
	Rel   string `xml:"rel,attr"`
}

// Meta is one package from primary.xml with its version, location, size and dependency entries.
type Meta struct {
	Name    string `xml:"name"`
	Arch    string `xml:"arch"`
	Version Entry  `xml:"version"`
	// Sum is the package checksum in hex, of the type primary.xml names.
	Sum string `xml:"checksum"`
	// Href holds the package path relative to the repo base URL.
	Href struct {
		Href string `xml:"href,attr"`
	} `xml:"location"`
	// Size holds the package file size in bytes.
	Size struct {
		Package int `xml:"package,attr"`
	} `xml:"size"`
	Provides   []Entry  `xml:"format>provides>entry"`
	Requires   []Entry  `xml:"format>requires>entry"`
	Recommends []Entry  `xml:"format>recommends>entry"`
	Conflicts  []Entry  `xml:"format>conflicts>entry"`
	Obsoletes  []Entry  `xml:"format>obsoletes>entry"`
	Files      []string `xml:"format>file"`
	repo       string
}

// EVR returns the package version as epoch:version-release, with epoch 0 when unset.
func (m *Meta) EVR() string { return m.Version.evr() }

func (e Entry) evr() string {
	s := cmp.Or(e.Epoch, "0") + ":" + e.Ver
	if e.Rel != "" {
		s += "-" + e.Rel
	}
	return s
}

// ParsePrimary reads repodata primary.xml packages built for arch or noarch; repo tags each package.
func ParsePrimary(r io.Reader, arch, repo string) ([]*Meta, error) {
	var out []*Meta
	d := xml.NewDecoder(r)
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "package" {
			m := &Meta{repo: repo}
			if err := d.DecodeElement(m, &se); err != nil {
				return nil, err
			}
			if m.Arch == arch || m.Arch == "noarch" {
				out = append(out, m)
			}
		}
	}
}

// Index holds the newest version of each package by name and the providers of each capability and file.
type Index struct {
	pkgs      map[string]*Meta
	providers map[string][]provider
	opt       Options
	warned    map[string]bool
}

// Repo returns the repo tag given to ParsePrimary.
func (m *Meta) Repo() string { return m.repo }

type provider struct {
	pkg *Meta
	ent Entry
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Options steer Resolve: Prefer wins a choice between providers, Weak also installs Recommends, Choice sees guesses.
type Options struct {
	Prefer []string                              `json:"prefer,omitempty"`
	Weak   bool                                  `json:"weak,omitempty"`
	Choice func(dep, picked string, choices int) `json:"-"`
}

func self(p *Meta) Entry {
	e := p.Version
	e.Name, e.Flags = p.Name, "EQ"
	return e
}

// NewIndex indexes the newest version of each package in all and orders providers by opt.Prefer.
func NewIndex(all []*Meta, opt Options) *Index {
	ix := &Index{pkgs: map[string]*Meta{}, providers: map[string][]provider{}, opt: opt, warned: map[string]bool{}}
	for _, p := range all {
		if old, ok := ix.pkgs[p.Name]; !ok || version.NewVersion(p.EVR()).Compare(version.NewVersion(old.EVR())) > 0 {
			ix.pkgs[p.Name] = p
		}
	}
	for _, p := range ix.pkgs {
		for _, e := range append(p.Provides, self(p)) {
			ix.providers[e.Name] = append(ix.providers[e.Name], provider{p, e})
		}
		for _, f := range p.Files {
			ix.providers[f] = append(ix.providers[f], provider{p, Entry{Name: f}})
		}
	}
	for name, ps := range ix.providers {
		slices.SortFunc(ps, func(a, b provider) int {
			return cmp.Or(cmp.Compare(b2i(slices.Contains(opt.Prefer, b.pkg.Name)), b2i(slices.Contains(opt.Prefer, a.pkg.Name))),
				cmp.Compare(b2i(b.pkg.Name == name), b2i(a.pkg.Name == name)),
				cmp.Compare(len(a.pkg.Name), len(b.pkg.Name)), strings.Compare(a.pkg.Name, b.pkg.Name))
		})
	}
	return ix
}

// Resolve returns the seeds and their requires closure, sorted by name; conditional deps are rechecked until stable.
func (ix *Index) Resolve(seeds []string) ([]*Meta, error) {
	type item struct {
		d    dep
		weak bool
	}
	picked := map[string]*Meta{}
	queue := make([]item, 0, len(seeds))
	for _, s := range seeds {
		queue = append(queue, item{d: dep{name: s}})
	}
	for {
		for len(queue) > 0 {
			it := queue[0]
			queue = queue[1:]
			added, err := ix.install(it.d, picked)
			if err != nil && !it.weak {
				return nil, err
			}
			for _, p := range added {
				for _, e := range p.Requires {
					if !strings.HasPrefix(e.Name, "rpmlib(") {
						queue = append(queue, item{d: parseDep(e)})
					}
				}
				for _, e := range p.Recommends {
					if ix.opt.Weak {
						queue = append(queue, item{parseDep(e), true})
					}
				}
			}
		}
		for _, name := range slices.Sorted(maps.Keys(picked)) {
			for _, e := range picked[name].Requires {
				if d := parseDep(e); d.op != "" && !ix.sat(d, picked) {
					queue = append(queue, item{d: d})
				}
			}
		}
		if len(queue) == 0 {
			break
		}
	}
	for _, p := range picked {
		for _, q := range picked {
			if p != q && ix.blocks(p, q) {
				return nil, fmt.Errorf("%s conflicts with or obsoletes %s", p.Name, q.Name)
			}
		}
	}
	out := make([]*Meta, 0, len(picked))
	for _, p := range picked {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b *Meta) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

type dep struct {
	op   string
	name string
	ent  Entry
	args []dep
}

func (d dep) String() string {
	if d.op == "" {
		return d.name
	}
	parts := make([]string, len(d.args))
	for i, a := range d.args {
		parts[i] = a.String()
	}
	return "(" + strings.Join(parts, " "+d.op+" ") + ")"
}

func parseDep(e Entry) dep {
	if !strings.HasPrefix(e.Name, "(") {
		return dep{name: e.Name, ent: e}
	}
	var toks []string
	for t := range strings.FieldsSeq(e.Name) {
		for ; strings.HasPrefix(t, "("); t = t[1:] {
			toks = append(toks, "(")
		}
		n := 0
		for ; strings.HasSuffix(t, ")") && strings.Count(t, ")") > strings.Count(t, "("); n++ {
			t = t[:len(t)-1]
		}
		toks = append(append(toks, t), slices.Repeat([]string{")"}, n)...)
	}
	d, _ := parseRich(toks)
	return d
}

var richFlags = map[string]string{"=": "EQ", "<": "LT", ">": "GT", "<=": "LE", ">=": "GE"}

func parseRich(toks []string) (dep, []string) {
	toks = toks[1:]
	d := dep{}
	for len(toks) > 0 && toks[0] != ")" {
		var term dep
		switch {
		case toks[0] == "(":
			term, toks = parseRich(toks)
		case slices.Contains([]string{"and", "or", "if", "unless", "else", "with", "without"}, toks[0]):
			if toks[0] != "else" {
				d.op = toks[0]
			}
			toks = toks[1:]
			continue
		default:
			term, toks = dep{name: toks[0], ent: Entry{Name: toks[0]}}, toks[1:]
			if len(toks) > 1 && richFlags[toks[0]] != "" {
				ep, vr, ok := strings.Cut(toks[1], ":")
				if !ok {
					ep, vr = "", toks[1]
				}
				v, r, _ := strings.Cut(vr, "-")
				term.ent = Entry{Name: term.name, Flags: richFlags[toks[0]], Epoch: ep, Ver: v, Rel: r}
				toks = toks[2:]
			}
		}
		d.args = append(d.args, term)
	}
	if len(toks) > 0 {
		toks = toks[1:]
	}
	if d.op == "" && len(d.args) == 1 {
		return d.args[0], toks
	}
	return d, toks
}

func (ix *Index) sat(d dep, picked map[string]*Meta) bool {
	a := d.args
	switch d.op {
	case "":
		return ix.match(d, picked) != nil
	case "and", "with":
		return !slices.ContainsFunc(a, func(x dep) bool { return !ix.sat(x, picked) })
	case "or":
		return slices.ContainsFunc(a, func(x dep) bool { return ix.sat(x, picked) })
	case "without":
		return ix.sat(a[0], picked) && !ix.sat(a[1], picked)
	case "if":
		if ix.sat(a[1], picked) {
			return ix.sat(a[0], picked)
		}
		return len(a) < 3 || ix.sat(a[2], picked)
	case "unless":
		if !ix.sat(a[1], picked) {
			return ix.sat(a[0], picked)
		}
		return len(a) < 3 || ix.sat(a[2], picked)
	}
	return false
}

// install picks packages for d into picked and returns the new ones; untriggered conditionals wait for the recheck.
func (ix *Index) install(d dep, picked map[string]*Meta) ([]*Meta, error) {
	if ix.sat(d, picked) {
		return nil, nil
	}
	a := d.args
	switch d.op {
	case "":
		var cands []*Meta
		for _, c := range ix.providers[d.name] {
			if ix.pkgs[c.pkg.Name] == c.pkg && overlaps(c.ent, d.ent) && !slices.Contains(cands, c.pkg) &&
				!slices.ContainsFunc(slices.Collect(maps.Values(picked)), func(q *Meta) bool { return ix.blocks(q, c.pkg) || ix.blocks(c.pkg, q) }) {
				cands = append(cands, c.pkg)
			}
		}
		if len(cands) == 0 {
			return nil, fmt.Errorf("unmet dependency %s", d)
		}
		p := cands[0]
		guess := len(cands) > 1 && p.Name != d.name && !slices.Contains(ix.opt.Prefer, p.Name)
		if i := slices.IndexFunc(cands, func(c *Meta) bool { return ix.recommended(c, picked) }); guess && i >= 0 {
			p, guess = cands[i], false
		}
		if guess && !ix.warned[d.name] {
			ix.warned[d.name] = true
			if ix.opt.Choice != nil {
				ix.opt.Choice(d.name, p.Name, len(cands))
			}
		}
		picked[p.Name] = p
		return []*Meta{p}, nil
	case "and", "with", "without":
		if d.op == "without" {
			a = a[:1]
		}
		var out []*Meta
		for _, x := range a {
			got, err := ix.install(x, picked)
			if err != nil {
				return nil, err
			}
			out = append(out, got...)
		}
		return out, nil
	case "or":
		var err error
		for _, x := range a {
			var got []*Meta
			if got, err = ix.install(x, picked); err == nil {
				return got, nil
			}
		}
		return nil, err
	case "if", "unless":
		if ix.sat(a[1], picked) == (d.op == "if") {
			return ix.install(a[0], picked)
		}
		if len(a) > 2 {
			return ix.install(a[2], picked)
		}
	}
	return nil, nil
}

func (ix *Index) blocks(p, q *Meta) bool {
	for _, e := range p.Conflicts {
		if slices.ContainsFunc(ix.providers[e.Name], func(c provider) bool { return c.pkg == q && overlaps(c.ent, e) }) {
			return true
		}
	}
	return slices.ContainsFunc(p.Obsoletes, func(e Entry) bool { return e.Name == q.Name && overlaps(self(q), e) })
}

func (ix *Index) match(d dep, pool map[string]*Meta) *Meta {
	for _, c := range ix.providers[d.name] {
		if pool[c.pkg.Name] == c.pkg && overlaps(c.ent, d.ent) {
			return c.pkg
		}
	}
	return nil
}

// overlaps reports whether a provide satisfies a requirement; an unversioned side matches any version.
func overlaps(prov, req Entry) bool {
	if req.Flags == "" || prov.Flags == "" || prov.Ver == "" {
		return true
	}
	if req.Rel == "" {
		prov.Rel = ""
	}
	c := version.NewVersion(prov.evr()).Compare(version.NewVersion(req.evr()))
	if prov.Flags != "EQ" {
		return true
	}
	switch req.Flags {
	case "LT":
		return c < 0
	case "LE":
		return c <= 0
	case "EQ":
		return c == 0
	case "GE":
		return c >= 0
	case "GT":
		return c > 0
	}
	return false
}

// recommended reports whether a picked package recommends c; libsolv prefers such providers even without weak deps.
func (ix *Index) recommended(c *Meta, picked map[string]*Meta) bool {
	for _, q := range picked {
		for _, e := range q.Recommends {
			if slices.ContainsFunc(ix.providers[e.Name], func(pr provider) bool { return pr.pkg == c && overlaps(pr.ent, e) }) {
				return true
			}
		}
	}
	return false
}
