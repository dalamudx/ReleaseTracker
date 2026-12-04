package version

import (
	"cmp"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/channelrule"
	"maps"
	"slices"
)

type DiagnosticRow struct {
	Tag    string             `json:"tag"`
	Reason string             `json:"reason"`
	Family *string            `json:"family"`
	Fields map[string]*string `json:"fields"`
}
type DiagnosticFamily struct {
	Family   string   `json:"family"`
	Count    int      `json:"count"`
	Examples []string `json:"examples"`
}
type Diagnostic struct {
	Basis, Reason *string
	Families      []DiagnosticFamily
	Rows          []DiagnosticRow
}

// Explain ordering only. Artifact conflicts are admission evidence, not different ordering families.
func Diagnose(cs []Candidate, p *channelrule.Pattern, pin string) (Diagnostic, error) {
	out := Diagnostic{Rows: []DiagnosticRow{}, Families: []DiagnosticFamily{}}
	cs = slices.Clone(cs)
	slices.SortStableFunc(cs, func(a, b Candidate) int { return cmp.Compare(a.Tag, b.Tag) })
	keys := make([]OrderKey, len(cs))
	groups := map[string]*DiagnosticFamily{}
	for i, c := range cs {
		k, e := c.AuditKey(p)
		if e != nil {
			return out, e
		}
		keys[i] = k
		if k.family == "" {
			continue
		}
		g := groups[k.family]
		if g == nil {
			g = &DiagnosticFamily{Family: k.family}
			groups[k.family] = g
		}
		g.Count++
		if len(g.Examples) < 3 {
			g.Examples = append(g.Examples, c.Tag)
		}
	}
	basis := ""
	if groups["version"] != nil {
		basis = "version"
		delete(groups, "integer")
	}
	if len(groups) == 1 {
		for family := range groups {
			basis = family
		}
	}
	if p.Extracts() {
		basis = "extracted"
	}
	if pin != "" {
		basis = "pinned"
	}
	if basis != "" {
		out.Basis = &basis
	}
	if len(groups) > 1 {
		for _, family := range slices.Sorted(maps.Keys(groups)) {
			out.Families = append(out.Families, *groups[family])
		}
	}
	if pin != "" || len(groups) == 1 {
		return out, nil
	}
	reason := "incomparable_versions"
	if len(groups) == 0 {
		reason = "unorderable_version"
	}
	out.Reason = &reason
	for i, c := range cs {
		row := DiagnosticRow{Tag: c.Tag, Fields: map[string]*string{}}
		if len(groups) > 1 {
			k := keys[i]
			if basis == "" || k.family == basis || groups[k.family] == nil {
				continue
			}
			row.Family = &k.family
			row.Reason = "incomparable_family"
		} else {
			row.Reason = "no_ordering_key"
			if c.Kind == "container" && compactHex.MatchString(c.Tag) && !digits.MatchString(c.Tag) {
				row.Reason = "ambiguous_hash"
			}
			if p.Extracts() {
				capture, e := p.Captures(c.Tag)
				if e != nil {
					return out, e
				}
				if capture == nil {
					row.Reason = "pattern_not_full_match"
				} else {
					row.Fields = capture
					v := capture["version"]
					r := capture["revision"]
					if v == nil || !dotted.MatchString(*v) {
						row.Reason = "invalid_numeric_version"
					} else if r != nil && *r != "" && !digits.MatchString(*r) {
						row.Reason = "invalid_numeric_revision"
					}
				}
			}
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}
