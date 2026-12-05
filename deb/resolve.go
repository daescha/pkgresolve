// Package deb resolves Debian package sets and their dependency closures from Packages indexes.
package deb

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"pault.ag/go/debian/control"
	"pault.ag/go/debian/dependency"
	"pault.ag/go/debian/version"
)

// Index holds the newest version of each package per architecture, keyed name:arch with Architecture: all as native.
type Index struct {
	native    string
	archs     []string
	pkgs      map[string]*control.BinaryIndex
	providers map[string][]provider
}

// NewIndex indexes packages built for native, the foreign architectures or all, keeping the newest of each.
func NewIndex(all []control.BinaryIndex, native string, foreign ...string) *Index {
	ix := &Index{native: native, archs: append([]string{native}, foreign...), pkgs: map[string]*control.BinaryIndex{}, providers: map[string][]provider{}}
	for i := range all {
		p := &all[i]
		if a := p.Architecture.String(); a != "all" && !slices.Contains(ix.archs, a) {
			continue
		}
		if old, ok := ix.pkgs[ix.Key(p)]; !ok || version.Compare(p.Version, old.Version) > 0 {
			ix.pkgs[ix.Key(p)] = p
		}
	}
	for _, p := range ix.pkgs {
		for _, r := range p.GetProvides().Relations {
			for _, v := range r.Possibilities {
				ix.providers[v.Name] = append(ix.providers[v.Name], provider{p, v.Version})
			}
		}
	}
	for _, ps := range ix.providers {
		slices.SortFunc(ps, func(a, b provider) int {
			return cmp.Or(cmp.Compare(priority(a.pkg), priority(b.pkg)), strings.Compare(a.pkg.Package, b.pkg.Package), ix.archRank(a.pkg)-ix.archRank(b.pkg))
		})
	}
	return ix
}

// Key returns the name:arch index key of p.
func (ix *Index) Key(p *control.BinaryIndex) string { return p.Package + ":" + ix.arch(p) }

func (ix *Index) arch(p *control.BinaryIndex) string {
	if a := p.Architecture.String(); a != "all" {
		return a
	}
	return ix.native
}

func (ix *Index) archRank(p *control.BinaryIndex) int { return slices.Index(ix.archs, ix.arch(p)) }

// Resolve returns Essential, seeds (name or name:arch) and their closure, skipping clashing candidates.
func (ix *Index) Resolve(seeds []string, recommends bool) ([]*control.BinaryIndex, error) {
	type item struct {
		rel  dependency.Relation
		from string
		weak bool
	}
	var queue []item
	for k, p := range ix.pkgs {
		if p.Values["Essential"] == "yes" && k == p.Package+":"+ix.native {
			seeds = append(seeds, p.Package)
		}
	}
	slices.Sort(seeds)
	for _, s := range seeds {
		rel, err := dependency.Parse(s)
		if err != nil || len(rel.Relations) != 1 {
			return nil, fmt.Errorf("seed %q: want one package", s)
		}
		queue = append(queue, item{rel: rel.Relations[0], from: ix.native})
	}
	picked := map[string]*control.BinaryIndex{}
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		if slices.ContainsFunc(it.rel.Possibilities, func(p dependency.Possibility) bool { return ix.match(p, it.from, picked, nil) != nil }) {
			continue
		}
		clashed := false
		var got *control.BinaryIndex
		for _, p := range it.rel.Possibilities {
			if got = ix.match(p, it.from, ix.pkgs, func(c *control.BinaryIndex) bool {
				bad := ix.clashes(c, picked)
				clashed = clashed || bad
				return !bad
			}); got != nil {
				break
			}
		}
		switch {
		case got == nil && it.weak:
			continue
		case got == nil && clashed:
			return nil, fmt.Errorf("unmet dependency %s of an %s package: every candidate conflicts with a picked package", it.rel.String(), it.from)
		case got == nil:
			return nil, fmt.Errorf("unmet dependency %s of an %s package", it.rel.String(), it.from)
		}
		picked[ix.Key(got)] = got
		from := ix.arch(got)
		for _, r := range append(got.GetPreDepends().Relations, got.GetDepends().Relations...) {
			queue = append(queue, item{rel: r, from: from})
		}
		if recommends {
			for _, r := range got.GetRecommends().Relations {
				queue = append(queue, item{r, from, true})
			}
		}
	}
	out := slices.Collect(maps.Values(picked))
	slices.SortFunc(out, func(a, b *control.BinaryIndex) int {
		return cmp.Or(strings.Compare(a.Package, b.Package), strings.Compare(ix.arch(a), ix.arch(b)))
	})
	return out, nil
}

// clashes reports whether c and a picked package conflict, break each other, or share a name without Multi-Arch: same.
func (ix *Index) clashes(c *control.BinaryIndex, picked map[string]*control.BinaryIndex) bool {
	against := func(p *control.BinaryIndex, pool map[string]*control.BinaryIndex) bool {
		for _, r := range append(p.GetConflicts().Relations, p.GetBreaks().Relations...) {
			for _, v := range r.Possibilities {
				if m := ix.match(v, "", pool, nil); m != nil && m.Package != p.Package {
					return true
				}
			}
		}
		return false
	}
	return against(c, picked) || slices.ContainsFunc(slices.Collect(maps.Values(picked)), func(q *control.BinaryIndex) bool {
		if q.Package == c.Package {
			return multiArch(c) != "same" || multiArch(q) != "same" || version.Compare(c.Version, q.Version) != 0
		}
		return against(q, map[string]*control.BinaryIndex{ix.Key(c): c})
	})
}

func multiArch(p *control.BinaryIndex) string { return p.Values["Multi-Arch"] }

// archOK applies Multi-Arch to a dependency of a from-arch package on c; an empty from (Conflicts, Breaks) matches all.
func (ix *Index) archOK(c *control.BinaryIndex, p dependency.Possibility, from string) bool {
	ca, ma, q := ix.arch(c), multiArch(c), ""
	if p.Arch != nil {
		q = p.Arch.String()
	}
	switch q {
	case "":
		return from == "" || ca == from || ma == "foreign"
	case "any":
		return from == "" || ca == from || ma == "foreign" || ma == "allowed"
	case "native":
		return ca == ix.native
	}
	return ca == q
}

func priority(p *control.BinaryIndex) int {
	if i := slices.Index([]string{"required", "important", "standard", "optional", "extra"}, p.Values["Priority"]); i >= 0 {
		return i
	}
	return 5
}

type provider struct {
	pkg *control.BinaryIndex
	ver *dependency.VersionRelation
}

// match returns the package in pool that satisfies p for a from-arch dependent and passes ok, by name, then provider.
func (ix *Index) match(p dependency.Possibility, from string, pool map[string]*control.BinaryIndex, ok func(*control.BinaryIndex) bool) *control.BinaryIndex {
	pass := func(c *control.BinaryIndex) bool { return ix.archOK(c, p, from) && (ok == nil || ok(c)) }
	for _, a := range ix.archs {
		if c, found := pool[p.Name+":"+a]; found && satisfies(c.Version, p.Version) && pass(c) {
			return c
		}
	}
	for _, c := range ix.providers[p.Name] {
		if pool[ix.Key(c.pkg)] != c.pkg || p.Version != nil && c.ver == nil || !pass(c.pkg) {
			continue
		}
		if c.ver == nil {
			return c.pkg
		}
		if v, err := version.Parse(c.ver.Number); err == nil && c.ver.Operator == "=" && satisfies(v, p.Version) {
			return c.pkg
		}
	}
	return nil
}

func satisfies(v version.Version, rel *dependency.VersionRelation) bool {
	if rel == nil {
		return true
	}
	want, err := version.Parse(rel.Number)
	if err != nil {
		return false
	}
	c := version.Compare(v, want)
	switch rel.Operator {
	case "<<":
		return c < 0
	case "<=":
		return c <= 0
	case "=":
		return c == 0
	case ">=":
		return c >= 0
	case ">>":
		return c > 0
	}
	return false
}
