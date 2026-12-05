package version

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/channelrule"
	"regexp"
	"slices"
	"strings"
)

type Candidate struct {
	Tag, Version, ChartVersion, Kind, Name, Identity string
	Source                                           int64
}
type OrderKey struct {
	family string
	key    Version
	digits []string
}

var digits = regexp.MustCompile(`^[0-9]+$`)
var dotted = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)*$`)
var compactHex = regexp.MustCompile(`(?i)^[0-9a-f]{7,64}$`)
var suffix = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)+-([A-Za-z][A-Za-z0-9.-]*)(?:\+.*)?$`)
var preLabel = regexp.MustCompile(`(?i)^(alpha|beta|rc|dev|pre|preview|nightly|canary)(?:[0-9.-]|$)`)
var tokens = regexp.MustCompile(`[A-Za-z0-9]+|[-._/]`)
var letters = regexp.MustCompile(`^[A-Za-z]+$`)
var specificity = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)*`)

func NormalizeTag(s string) string {
	s = strings.TrimSpace(s)
	for _, p := range []string{"version/", "release/"} {
		if strings.HasPrefix(strings.ToLower(s), p) {
			s = s[len(p):]
			break
		}
	}
	if len(s) > 1 && s[0] == 'v' && s[1] >= '0' && s[1] <= '9' {
		s = s[1:]
	}
	return s
}
func numericParts(s string) []string {
	p := strings.Split(s, ".")
	for i := range p {
		p[i] = number(p[i])
	}
	for len(p) > 1 && p[len(p)-1] == "0" {
		p = p[:len(p)-1]
	}
	return p
}

// AuditKey returns the tag's ordering family and value; different families cannot pick a deployment winner.
func (c Candidate) AuditKey(pattern *channelrule.Pattern) (OrderKey, error) {
	s := c.Version
	if c.Kind == "helm" {
		s = c.ChartVersion
		if s == "" {
			s = c.Tag
		}
	} else if c.Kind == "container" {
		s = c.Tag
	}
	if pattern.Extracts() {
		v, r, err := pattern.Extract(s)
		if err != nil {
			return OrderKey{}, err
		}
		if r == "" {
			r = "0"
		}
		if !dotted.MatchString(v) || !digits.MatchString(r) {
			return OrderKey{}, nil
		}
		return OrderKey{family: "extracted", key: Version{release: numericParts(v)}, digits: []string{number(r)}}, nil
	}
	return c.defaultRank(NormalizeTag(s)), nil
}
func (c Candidate) defaultRank(s string) OrderKey {
	if c.Kind == "container" && compactHex.MatchString(s) && !digits.MatchString(s) {
		return OrderKey{}
	}
	if v, ok := Parse(s); ok {
		f := "version"
		if digits.MatchString(s) {
			f = "integer"
		}
		if m := suffix.FindStringSubmatch(s); c.Kind == "container" && m != nil && !preLabel.MatchString(m[1]) {
			f = "variant:" + strings.ToLower(m[1])
		}
		return OrderKey{family: f, key: v}
	}
	ts := tokens.FindAllString(s, -1)
	if len(ts) == 0 || strings.Join(ts, "") != s {
		return OrderKey{}
	}
	var f strings.Builder
	var ns []string
	for _, t := range ts {
		switch {
		case digits.MatchString(t):
			ns = append(ns, number(t))
			f.WriteByte('#')
		case letters.MatchString(t):
			if digits.MatchString(ts[0]) {
				return OrderKey{}
			}
			f.WriteString(t)
		case len(t) == 1 && strings.Contains("-._/", t):
			f.WriteString(t)
		default:
			return OrderKey{}
		}
	}
	if len(ns) == 0 {
		return OrderKey{}
	}
	return OrderKey{family: "natural:" + f.String(), digits: ns}
}
func (a OrderKey) compare(b OrderKey) int {
	if c := a.key.Compare(b.key); c != 0 {
		return c
	}
	return slices.CompareFunc(a.digits, b.digits, numericCmp)
}

// Unconfigured histories use the legacy version-only order, not channel tag families.
func (c Candidate) LegacyAuditKey() OrderKey {
	s := c.Version
	if c.Kind == "helm" {
		s = c.ChartVersion
		if s == "" {
			s = c.Tag
		}
	}
	if v, ok := Parse(s); ok {
		return OrderKey{family: "version", key: v}
	}
	return OrderKey{}
}

func (a OrderKey) Family() string { return a.family }
func (a OrderKey) CompareHistory(b OrderKey) int {
	if n := strings.Compare(a.family, b.family); n != 0 {
		return n
	}
	return a.compare(b)
}
func (c Candidate) before(b Candidate) bool {
	if (c.Kind == "container") != (b.Kind == "container") {
		return c.Kind != "container"
	}
	components := func(v string) int {
		s := specificity.FindString(NormalizeTag(v))
		if s == "" {
			return 0
		}
		return 1 + strings.Count(s, ".")
	}
	if a, n := components(c.Tag), components(b.Tag); a != n {
		return a > n
	}
	if c.Tag != b.Tag {
		return c.Tag < b.Tag
	}
	if c.Kind != b.Kind {
		return c.Kind < b.Kind
	}
	return c.Name < b.Name
}

// Rank also distinguishes ambiguous artifacts from missing or incomparable ordering keys.
func Rank(cs []Candidate, pattern *channelrule.Pattern, exact string) (int, string, error) {
	keys := make([]OrderKey, len(cs))
	hasVersion := false
	for i, c := range cs {
		if exact != "" {
			if c.Tag == exact {
				keys[i] = OrderKey{family: "pinned"}
			}
		} else {
			var err error
			keys[i], err = c.AuditKey(pattern)
			if err != nil {
				return -1, "", err
			}
		}
		hasVersion = hasVersion || keys[i].family == "version"
	}
	best := -1
	var identities map[struct {
		id   int64
		kind string
	}]string
	ambiguous := false
	for i, k := range keys {
		if k.family == "" || (hasVersion && k.family == "integer") {
			continue
		}
		if best >= 0 && k.family != keys[best].family {
			return -1, "incomparable_versions", nil
		}
		cmp := 1
		if best >= 0 {
			cmp = k.compare(keys[best])
		}
		if cmp < 0 {
			continue
		}
		if cmp > 0 {
			identities = map[struct {
				id   int64
				kind string
			}]string{}
			ambiguous = false
			best = i
		}
		id := struct {
			id   int64
			kind string
		}{cs[i].Source, cs[i].Kind}
		if prev, ok := identities[id]; ok && prev != cs[i].Identity {
			ambiguous = true
		}
		identities[id] = cs[i].Identity
		if cs[i].before(cs[best]) {
			best = i
		}
	}
	if ambiguous {
		return -1, "artifact_conflict", nil
	}
	if best < 0 {
		return -1, "unorderable_version", nil
	}
	return best, "", nil
}
