package source

import (
	"cmp"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/channelrule"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
	"regexp"
	"slices"
	"strings"
)

var probeVersion = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)(?:\.([0-9]+))?(?:[.\-](.*))?$`)
var probeTokens = regexp.MustCompile(`[0-9]+|[^0-9]+`)
var normalizeProbeSuffix = strings.NewReplacer("-", ".", "_", ".")
var commitSuffix = regexp.MustCompile(`(?i)(?:^|[._-])[0-9a-f]{7,64}$`)

func specialTag(s string) bool {
	switch s {
	case "edge", "latest", "main", "nightly", "stable":
		return true
	}
	return false
}
func namedFloating(s string) bool {
	s = strings.ToLower(s)
	return specialTag(s) || s == "dev" || s == "canary" || s == "beta" || s == "alpha"
}
func probeNumber(a, b string) int {
	a = strings.TrimLeft(a, "0")
	b = strings.TrimLeft(b, "0")
	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}

type probeTag struct {
	tag    string
	parts  []string
	tokens []string
	group  int
}

func probeKey(tag string) probeTag {
	k := probeTag{tag: tag, parts: probeVersion.FindStringSubmatch(tag)}
	s := tag
	switch {
	case specialTag(tag):
		return k
	case k.parts != nil:
		k.group = 1
		s = k.parts[4]
	default:
		k.group = 2
	}
	s = normalizeProbeSuffix.Replace(strings.ToLower(s))
	k.tokens = probeTokens.FindAllString(s, -1)
	return k
}
func cmpProbe(a, b probeTag) int {
	if a.group != b.group {
		return cmp.Compare(a.group, b.group)
	}
	if a.group == 0 {
		return 0
	}
	if a.group == 1 {
		for i := 1; i <= 3; i++ {
			if c := probeNumber(a.parts[i], b.parts[i]); c != 0 {
				return -c
			}
		}
		if (a.parts[4] == "") != (b.parts[4] == "") {
			if a.parts[4] == "" {
				return -1
			}
			return 1
		}
	}
	return -slices.CompareFunc(a.tokens, b.tokens, func(x, y string) int {
		xn, yn := x[0] >= '0' && x[0] <= '9', y[0] >= '0' && y[0] <= '9'
		if xn && yn {
			return probeNumber(x, y)
		}
		if xn {
			return 1
		}
		if yn {
			return -1
		}
		return strings.Compare(x, y)
	})
}

type probeChannel struct {
	uc.Channel
	rules channelrule.Rules
}
type probePlan struct {
	window   []string
	eligible map[string]bool
	channels []probeChannel
}

func (p probePlan) channel(tag string) (*string, bool) {
	for _, c := range p.channels {
		if yes, e := c.rules.Accepts(tag); e == nil && yes {
			return &c.Name, true
		}
	}
	return nil, false
}

// List order is preserved for equal version keys. Observation time schedules a probe, never a release winner.
func compileProbeChannels(in uc.Input) probePlan {
	p := probePlan{eligible: map[string]bool{}}
	chs := in.Channels
	if len(chs) == 0 {
		chs = []uc.Channel{{Enabled: true}}
	}
	for _, c := range chs {
		if c.Enabled {
			r, e := channelrule.Compile(c.Include, c.Exclude)
			if e == nil {
				p.channels = append(p.channels, probeChannel{c, r})
			}
		}
	}
	return p
}
func (p probePlan) plan(tags []string, in uc.Input) (probePlan, error) {
	var ranked []probeTag
	for _, tag := range tags {
		if p.eligible[tag] {
			continue
		}
		if _, ok := p.channel(tag); ok {
			p.eligible[tag] = true
			ranked = append(ranked, probeKey(tag))
		}
	}
	slices.SortStableFunc(ranked, cmpProbe)
	var cs []selection.Candidate
	for _, k := range ranked {
		cs = append(cs, selection.Candidate{Kind: "container", Release: discovery.Release{Tag: k.tag, Version: k.tag, Name: k.tag}})
	}
	var winners []string
	for _, c := range p.channels {
		d, e := selection.Decide(cs, "container", c.Type, c.Include, c.Exclude, false)
		if e != nil {
			return p, e
		}
		if d.Winner >= 0 {
			tag := cs[d.Winner].Tag
			if !slices.Contains(winners, tag) {
				winners = append(winners, tag)
			}
		}
	}
	observed := in.ObservedAt
	slices.SortStableFunc(winners, func(a, b string) int { return strings.Compare(observed[a], observed[b]) })
	seen := map[string]bool{}
	add := func(tag string) {
		if p.eligible[tag] && !seen[tag] && len(p.window) < in.Source.Limit {
			p.window = append(p.window, tag)
			seen[tag] = true
		}
	}
	for _, tag := range winners {
		add(tag)
	}
	for _, tag := range in.PriorityAliases {
		add(tag)
	}
	var known, unseen []probeTag
	for _, k := range ranked {
		if seen[k.tag] {
			continue
		}
		if _, ok := observed[k.tag]; ok {
			known = append(known, k)
		} else {
			unseen = append(unseen, k)
		}
	}
	oldest := slices.Clone(known)
	slices.SortStableFunc(oldest, func(a, b probeTag) int { return strings.Compare(observed[a.tag], observed[b.tag]) })
	if len(unseen) > 0 {
		for _, k := range oldest {
			if namedFloating(k.tag) || k.parts != nil && !commitSuffix.MatchString(k.parts[4]) {
				add(k.tag)
				break
			}
		}
		for _, k := range unseen {
			add(k.tag)
		}
	}
	budget := min(3, max(1, in.Source.Limit/3))
	for _, k := range known {
		if budget > 0 && !seen[k.tag] && namedFloating(k.tag) {
			add(k.tag)
			budget--
		}
	}
	for _, k := range oldest {
		add(k.tag)
	}
	return p, nil
}
