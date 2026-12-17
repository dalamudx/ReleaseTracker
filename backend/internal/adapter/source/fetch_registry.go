package source

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"net/http"
	"slices"
	"strings"
)

func registryFailure(e error) *uc.Failure {
	var httpErr *HTTPFailure
	if errors.As(e, &httpErr) {
		return classifiedFailure(e)
	}
	switch e.Error() {
	case "registry_authentication_failed", "registry_access_denied", "registry_repository_not_found":
		return &uc.Failure{Code: e.Error()}
	}
	if e.Error() == "registry_redirect_rejected" || e.Error() == "registry_redirect_limit" {
		return &uc.Failure{Code: "source_redirect_rejected"}
	}
	if errors.Is(e, errRegistryURL) {
		return &uc.Failure{Code: "security_validation_failed"}
	}
	if errors.Is(e, errRegistryTransport) {
		return &uc.Failure{Code: "upstream_connection_failed", Retryable: true}
	}
	return classifiedFailure(e)
}
func (state *probeHistory) readRegistry(ctx context.Context, in uc.Input, wire http.RoundTripper) (uc.Result, error) {
	if in.Source.Limit < 1 {
		return uc.Result{}, errors.New("invalid_source_policy")
	}
	policy := compileProbeChannels(in)
	extra, e := state.pending(in, policy)
	if e != nil {
		return uc.Result{}, e
	}
	in.PriorityAliases = append(slices.Clone(in.PriorityAliases), extra...)
	scan, e := OpenRegistry(in.Source, wire)
	if e != nil {
		return uc.Result{Failure: registryFailure(e)}, nil
	}
	tags, e := scan.Tags(ctx)
	if ctx.Err() != nil {
		return uc.Result{}, ctx.Err()
	}
	if e != nil {
		return uc.Result{Failure: registryFailure(e)}, nil
	}
	plan, e := policy.plan(tags, in)
	if e != nil {
		return uc.Result{}, e
	}
	prev := map[string]RegistryObservation{}
	byDigest := map[string][]string{}
	pointer := map[string]string{}
	result := uc.Result{}
	b := &result.Batch
	b.Listed = tags
	for _, c := range in.History {
		if name, ok := plan.channel(c.Tag); ok {
			if name != nil && *name != "" {
				c.Channel = name
			}
			b.Observed = append(b.Observed, c)
		}
	}
	for _, a := range in.Pointers {
		d := strings.ToLower(a.Digest)
		pointer[a.Tag] = d
		byDigest[d] = append(byDigest[d], a.Tag)
		prev[a.Tag] = RegistryObservation{Tag: a.Tag, Digest: d, Pushed: a.Pushed, Registered: a.Registered, Modified: a.Modified}
	}
	var probed []RegistryObservation
	done := map[string]bool{}
	var promoted []string
	for len(probed) < in.Source.Limit && (len(plan.window) > 0 || len(promoted) > 0) {
		var tag string
		if len(promoted) > 0 {
			tag, promoted = promoted[0], promoted[1:]
		} else {
			tag, plan.window = plan.window[0], plan.window[1:]
		}
		if done[tag] {
			continue
		}
		done[tag] = true
		v, e := scan.Resolve(ctx, tag)
		if ctx.Err() != nil {
			return uc.Result{}, ctx.Err()
		}
		if e != nil {
			failure := registryFailure(e)
			switch failure.Code {
			case "security_validation_failed", "outbound_address_rejected", "registry_authentication_failed", "registry_access_denied":
				return uc.Result{Failure: failure}, nil
			}
			v = RegistryObservation{Tag: tag}
		}
		probed = append(probed, v)
		if d := pointer[tag]; v.Digest != "" && d != "" && d != strings.ToLower(v.Digest) {
			var siblings []string
			for _, other := range byDigest[d] {
				if plan.eligible[other] && !done[other] && !slices.Contains(promoted, other) {
					siblings = append(siblings, other)
				}
			}
			promoted = append(siblings, promoted...)
		}
	}
	if e = scan.Enrich(ctx, probed, prev); e != nil {
		return uc.Result{}, e
	}
	for _, o := range probed {
		c := selection.Candidate{Tracker: in.Tracker, Kind: "container", Release: discovery.Release{Name: o.Tag, Tag: o.Tag, Version: o.Tag, URL: scan.origin.String() + "/" + scan.image + ":" + o.Tag}, RegistryModified: o.Modified, RegistryCreated: o.Registered, RegistryPushed: o.Pushed}
		if name, _ := plan.channel(c.Tag); name != nil && *name != "" {
			c.Channel = name
		}
		if o.Digest != "" {
			c.Commit = &o.Digest
		} else {
			ok := false
			c.Confirmed = &ok
		}
		b.Items = append(b.Items, c)
		b.Observed = append(b.Observed, c)
	}
	b.Filtered = len(b.Items)
	return result, nil
}
