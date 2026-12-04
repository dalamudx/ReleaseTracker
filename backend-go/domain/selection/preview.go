package selection

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/channelrule"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
)

func PreviewTags(tags []string, typ, include, exclude string) (version.Preview, error) {
	rules, err := channelrule.Compile(include, exclude)
	if err != nil {
		return version.Preview{}, err
	}
	pin := version.PinnedAlias(include)
	seen := map[string]bool{}
	var cs []version.Candidate
	for _, tag := range tags {
		if seen[tag] {
			continue
		}
		seen[tag] = true
		ok, err := rules.Accepts(tag)
		if err != nil {
			return version.Preview{}, err
		}
		if ok && eligible("container", typ, pin, tag, false) {
			cs = append(cs, version.Candidate{Kind: "container", Tag: tag, Version: tag, Name: tag})
		}
	}
	return version.PreviewOrder(cs, rules.Include, pin)
}
