package version

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/channelrule"
	"sort"
)

type PreviewGroup struct {
	Tag    string  `json:"tag"`
	Family *string `json:"family"`
}
type Preview struct {
	Selected *string        `json:"selected"`
	Reason   *string        `json:"reason"`
	Groups   []PreviewGroup `json:"groups"`
}

// Preview order groups audit rows across families; only Rank may select a winner.
func PreviewOrder(cs []Candidate, p *channelrule.Pattern, pin string) (Preview, error) {
	out := Preview{Groups: make([]PreviewGroup, 0, len(cs))}
	i, reason, err := Rank(cs, p, pin)
	if err != nil {
		return Preview{}, err
	}
	if len(cs) == 0 {
		reason = "no_eligible_version"
	}
	if i >= 0 {
		out.Selected = &cs[i].Tag
	} else {
		out.Reason = &reason
	}
	ordered := make([]struct {
		c Candidate
		k order
	}, len(cs))
	for i, c := range cs {
		k, err := c.rank(p)
		if err != nil {
			return Preview{}, err
		}
		ordered[i].c, ordered[i].k = c, k
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		if a.k.family != b.k.family {
			return a.k.family > b.k.family
		}
		if comp := a.k.compare(b.k); comp != 0 {
			return comp > 0
		}
		return a.c.before(b.c)
	})
	for _, v := range ordered {
		g := PreviewGroup{Tag: v.c.Tag}
		if v.k.family != "" {
			g.Family = &v.k.family
		}
		out.Groups = append(out.Groups, g)
	}
	return out, nil
}
