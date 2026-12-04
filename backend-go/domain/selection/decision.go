package selection

import (
	"regexp"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
)

// Winner indexes the inventory, not the filtered slice. Pending winners can be displayed, never deployed.
type Decision struct {
	State, Reason string
	Winner        int
	Aliases       []string
}

var imagePre = regexp.MustCompile(`(?i)(?:^|[-._])(?:alpha|beta|rc|dev|nightly|canary|pre)(?:[0-9._-]|$)`)
var displayParts = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)(?:\.([0-9]+))?`)

func CompatibleDisplay(tag, label string) bool {
	a, b := displayParts.FindStringSubmatch(tag), displayParts.FindStringSubmatch(label)
	if a == nil || b == nil {
		return false
	}
	for i := 1; i < len(a); i++ {
		if a[i] != "" && b[i] != "" && strings.TrimLeft(a[i], "0") != strings.TrimLeft(b[i], "0") {
			return false
		}
	}
	return true
}

func Decide(cs []Candidate, kind, channelType, include, exclude string, bootstrap bool) (Decision, error) {
	empty := Decision{State: "empty", Reason: "no_eligible_version", Winner: -1}
	var in, out *regexp.Regexp
	var err error
	if include != "" {
		in, err = regexp.Compile(include)
		if err != nil {
			return empty, err
		}
	}
	if exclude != "" {
		out, err = regexp.Compile(exclude)
		if err != nil {
			return empty, err
		}
	}
	pin := version.PinnedAlias(include)
	keys := []version.Candidate{}
	idx := []int{}
	matched := false
	for i, c := range cs {
		if in != nil && !in.MatchString(c.Tag) || out != nil && out.MatchString(c.Tag) {
			continue
		}
		matched = true
		if kind == "container" && pin != "" && c.Tag != pin {
			continue
		}
		if kind != "helm" && !(kind == "container" && pin != "") {
			pre := c.Prerelease
			if kind == "container" {
				pre = imagePre.MatchString(c.Tag)
			}
			if channelType == "release" && pre || channelType == "prerelease" && !pre {
				continue
			}
		}
		chart := ""
		if c.ChartVersion != nil {
			chart = *c.ChartVersion
		}
		keys = append(keys, version.Candidate{Kind: kind, Tag: c.Tag, Name: c.Name, Version: c.Version, ChartVersion: chart, Identity: c.Identity()})
		idx = append(idx, i)
	}
	if len(idx) == 0 {
		if !matched && len(cs) > 0 && (in != nil || out != nil) {
			empty.Reason = "no_matching_tag"
		}
		return empty, nil
	}
	pos, reason := version.Rank(keys, in, pin)
	if pos < 0 {
		empty.Reason = reason
		if reason == "artifact_conflict" {
			empty.State = "conflict"
		}
		return empty, nil
	}
	winner := cs[idx[pos]]
	d := Decision{State: "ready", Winner: idx[pos]}
	id := winner.Identity()
	if kind == "container" && (id == "" || winner.Confirmed != nil && !*winner.Confirmed) {
		d.State = "pending"
		d.Reason = "manifest_unconfirmed"
		if bootstrap {
			d.Reason = "awaiting_check"
		}
	}
	if id == "" {
		d.Aliases = []string{winner.Tag}
	} else {
		for _, c := range cs {
			if c.Identity() == id {
				d.Aliases = append(d.Aliases, c.Tag)
			}
		}
		slices.Sort(d.Aliases)
	}
	return d, nil
}
