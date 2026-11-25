package debresolve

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

// Index holds the newest version of each package installable on one architecture.
type Index struct {
	pkgs      map[string]*control.BinaryIndex
	providers map[string][]provider
}

func NewIndex(all []control.BinaryIndex, arch string) *Index {
	ix := &Index{pkgs: map[string]*control.BinaryIndex{}, providers: map[string][]provider{}}
	for i := range all {
		p := &all[i]
		if a := p.Architecture.String(); a != arch && a != "all" {
			continue
		}
		if old, ok := ix.pkgs[p.Package]; !ok || version.Compare(p.Version, old.Version) > 0 {
			ix.pkgs[p.Package] = p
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
			return cmp.Or(cmp.Compare(priority(a.pkg), priority(b.pkg)), strings.Compare(a.pkg.Package, b.pkg.Package))
		})
	}
	return ix
}

// Resolve returns Essential, seeds and their closure by name, skipping clashing candidates; recommends adds Recommends.
func (ix *Index) Resolve(seeds []string, recommends bool) ([]*control.BinaryIndex, error) {
	type item struct {
		rel  dependency.Relation
		weak bool
	}
	var queue []item
	for _, p := range ix.pkgs {
		if p.Values["Essential"] == "yes" {
			seeds = append(seeds, p.Package)
		}
	}
	slices.Sort(seeds)
	for _, s := range seeds {
		queue = append(queue, item{rel: dependency.Relation{Possibilities: []dependency.Possibility{{Name: s}}}})
	}
	picked := map[string]*control.BinaryIndex{}
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		if slices.ContainsFunc(it.rel.Possibilities, func(p dependency.Possibility) bool { return ix.match(p, picked, nil) != nil }) {
			continue
		}
		clashed := false
		var got *control.BinaryIndex
		for _, p := range it.rel.Possibilities {
			if got = ix.match(p, ix.pkgs, func(c *control.BinaryIndex) bool {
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
			return nil, fmt.Errorf("unmet dependency %s: every candidate conflicts with a picked package", it.rel.String())
		case got == nil:
			return nil, fmt.Errorf("unmet dependency %s", it.rel.String())
		}
		picked[got.Package] = got
		for _, r := range append(got.GetPreDepends().Relations, got.GetDepends().Relations...) {
			queue = append(queue, item{rel: r})
		}
		if recommends {
			for _, r := range got.GetRecommends().Relations {
				queue = append(queue, item{r, true})
			}
		}
	}
	out := make([]*control.BinaryIndex, 0, len(picked))
	for _, p := range picked {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b *control.BinaryIndex) int { return strings.Compare(a.Package, b.Package) })
	return out, nil
}

// clashes reports whether c's Conflicts or Breaks match a picked package, or a picked package's match c.
func (ix *Index) clashes(c *control.BinaryIndex, picked map[string]*control.BinaryIndex) bool {
	against := func(p *control.BinaryIndex, pool map[string]*control.BinaryIndex) bool {
		for _, r := range append(p.GetConflicts().Relations, p.GetBreaks().Relations...) {
			for _, v := range r.Possibilities {
				if m := ix.match(v, pool, nil); m != nil && m != p {
					return true
				}
			}
		}
		return false
	}
	return against(c, picked) || slices.ContainsFunc(slices.Collect(maps.Values(picked)), func(q *control.BinaryIndex) bool {
		return against(q, map[string]*control.BinaryIndex{c.Package: c})
	})
}

// priority ranks a package by its Priority field as apt does when it picks among providers; unknown ranks last.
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

// match returns the package in pool that satisfies p and passes ok (nil passes all), by name first, then by a provider.
func (ix *Index) match(p dependency.Possibility, pool map[string]*control.BinaryIndex, ok func(*control.BinaryIndex) bool) *control.BinaryIndex {
	pass := func(c *control.BinaryIndex) bool { return ok == nil || ok(c) }
	if c, found := pool[p.Name]; found && satisfies(c.Version, p.Version) && pass(c) {
		return c
	}
	for _, c := range ix.providers[p.Name] {
		if pool[c.pkg.Package] != c.pkg || p.Version != nil && c.ver == nil || !pass(c.pkg) {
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
