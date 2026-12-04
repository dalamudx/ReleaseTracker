package source

import (
	"cmp"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
	"slices"
	"sync"
)

type probeIdentity struct{ tag, digest string }
type probeSelection struct {
	identities []probeIdentity
	observed   map[string]string
}
type probeHistory struct {
	mu      sync.Mutex
	sources map[int64]probeSelection
}

// Scheduler-local priority is not deployment evidence: after restart, or when winners change,
// check each displayed winner again until its own persisted observation advances.
func (state *probeHistory) pending(in uc.Input, p probePlan) ([]string, error) {
	var pins, winners []string
	var ids []probeIdentity
	for _, ch := range p.channels {
		pin := version.PinnedAlias(ch.Include)
		if pin != "" {
			pins = append(pins, pin)
			ids = append(ids, probeIdentity{tag: pin})
		}
		var cs []version.Candidate
		for _, h := range in.History {
			ok, e := ch.rules.Accepts(h.Tag)
			if e != nil {
				return nil, e
			}
			if ok {
				cs = append(cs, version.Candidate{Tag: h.Tag, Version: h.Version, Kind: "container", Name: h.Name, Identity: h.Identity()})
			}
		}
		i, _, e := version.Rank(cs, ch.rules.Include, pin)
		if e != nil {
			return nil, e
		}
		if i >= 0 {
			w := cs[i]
			ids = append(ids, probeIdentity{w.Tag, w.Identity})
			winners = append(winners, w.Tag)
		}
	}
	slices.SortFunc(ids, func(a, b probeIdentity) int {
		return cmp.Or(cmp.Compare(a.tag, b.tag), cmp.Compare(a.digest, b.digest))
	})
	ids = slices.Compact(ids)
	state.mu.Lock()
	defer state.mu.Unlock()
	prev := state.sources[in.ID]
	if len(ids) == 0 {
		delete(state.sources, in.ID)
		return nil, nil
	}
	if !slices.Equal(ids, prev.identities) {
		prev = probeSelection{ids, map[string]string{}}
		for _, v := range ids {
			prev.observed[v.tag] = in.ObservedAt[v.tag]
		}
		state.sources[in.ID] = prev
	}
	var due []string
	for _, tag := range append(pins, winners...) {
		if prev.observed[tag] == in.ObservedAt[tag] && !slices.Contains(due, tag) {
			due = append(due, tag)
		}
	}
	return due, nil
}
