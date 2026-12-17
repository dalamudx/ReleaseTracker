package source

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/channelrule"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/outboundhttp"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"net"
	"net/http"
	"strings"
)

var errTLSValidation = errors.New("security_validation_failed")

func transportFailure(e error) error {
	var cert *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	var timeout net.Error
	switch {
	case errors.Is(e, outboundhttp.ErrDestination):
		return outboundhttp.ErrDestination
	case errors.As(e, &cert) || errors.As(e, &unknown) || errors.As(e, &host):
		return errTLSValidation
	case errors.As(e, &timeout) && timeout.Timeout():
		return context.DeadlineExceeded
	default:
		return errProviderRequest
	}
}
func classifiedFailure(e error) *uc.Failure {
	var h *HTTPFailure
	switch {
	case errors.As(e, &h):
		return &uc.Failure{Code: h.Error(), Retryable: h.Retryable(), RetryAfter: h.RetryAfter, Upstream: h.diagnostic}
	case errors.Is(e, errGitHubPayload), errors.Is(e, errProviderPayload), errors.Is(e, errRegistryPayload):
		return &uc.Failure{Code: "upstream_invalid_response"}
	case errors.Is(e, context.DeadlineExceeded):
		return &uc.Failure{Code: "upstream_timeout", Retryable: true}
	case errors.Is(e, outboundhttp.ErrDestination):
		return &uc.Failure{Code: "outbound_address_rejected"}
	case errors.Is(e, errProviderURL) || errors.Is(e, errTLSValidation):
		return &uc.Failure{Code: "security_validation_failed"}
	case errors.Is(e, errProviderRequest):
		return &uc.Failure{Code: "upstream_connection_failed", Retryable: true}
	default:
		switch e.Error() {
		case "github_token_required":
			return &uc.Failure{Code: "github_token_required"}
		case "invalid_github_source", "unsupported_github_fetch_mode", "missing_chart", "invalid_source_policy", "unsupported_source_type":
			return &uc.Failure{Code: "invalid_source_config"}
		}
		return &uc.Failure{Code: "fetch_failed"}
	}
}

// ReleaseReader reads one admitted source. Registries return the complete tag list and a bounded set of manifest observations.
func ReleaseReader(wire http.RoundTripper) uc.Reader {
	probes := probeHistory{sources: map[int64]probeSelection{}}
	return func(ctx context.Context, in uc.Input) (uc.Result, error) {
		if in.Source.Kind == "container" {
			return probes.readRegistry(ctx, in, wire)
		}
		type compiled struct {
			uc.Channel
			rules channelrule.Rules
		}
		var channels []compiled
		for _, c := range in.Channels {
			if !c.Enabled {
				continue
			}
			rules, e := channelrule.Compile(c.Include, c.Exclude)
			if e == nil {
				channels = append(channels, compiled{c, rules})
			}
		}
		match := func(r discovery.Release) (*string, bool) {
			if len(in.Channels) == 0 {
				if r.Prerelease {
					return nil, false
				}
				for _, k := range []string{"alpha", "beta", "rc", "pre", "dev", "snapshot"} {
					if strings.Contains(strings.ToLower(r.Version), k) {
						return nil, false
					}
				}
				return nil, true
			}
			for _, c := range channels {
				if in.Source.Kind != "helm" && (c.Type == "release" && r.Prerelease || c.Type == "prerelease" && !r.Prerelease) {
					continue
				}
				ok, e := c.rules.Accepts(r.Tag)
				if e == nil && ok {
					return &c.Name, true
				}
			}
			return nil, false
		}
		rows, e := FetchReleases(ctx, in.Source, wire, func(r discovery.Release) bool { _, ok := match(r); return ok })
		if ctx.Err() != nil {
			return uc.Result{}, ctx.Err()
		}
		if e != nil {
			return uc.Result{Failure: classifiedFailure(e)}, nil
		}
		warnings, e := ApplyReleaseNotes(ctx, in.Source, rows, wire)
		if e != nil {
			return uc.Result{}, e
		}
		result := uc.Result{Warning: len(warnings) > 0}
		b := &result.Batch
		eligible := func(c selection.Candidate) (selection.Candidate, bool) {
			name, ok := match(c.Release)
			if name != nil && *name != "" {
				c.Channel = name
			}
			return c, ok
		}
		for _, c := range in.History {
			if v, ok := eligible(c); ok {
				b.Observed = append(b.Observed, v)
			}
		}
		for _, r := range rows {
			c, ok := eligible(selection.Candidate{Tracker: in.Tracker, Kind: in.Source.Kind, Release: r})
			b.Items = append(b.Items, c)
			if ok {
				b.Observed = append(b.Observed, c)
				b.Filtered++
			}
		}
		return result, nil
	}
}
