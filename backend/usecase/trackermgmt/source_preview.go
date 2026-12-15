package trackermgmt

import (
	"context"
	"encoding/base64"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
)

type SourcePreview struct {
	Resolve   func(context.Context, Config) (discovery.Source, error)
	NewReader func() fetch.Reader
}

type PreviewItem struct {
	Tag        string `json:"tag"`
	Version    string `json:"version"`
	Digest     string `json:"digest,omitempty"`
	Prerelease bool   `json:"prerelease,omitempty"`
	Body       string `json:"body,omitempty"`
}

type PreviewResult struct {
	Items             []PreviewItem     `json:"items"`
	Selected          string            `json:"selected,omitempty"`
	SelectedByChannel map[string]string `json:"selected_by_channel,omitempty"`
	Warning           string            `json:"warning,omitempty"`
}

type PreviewFailure struct {
	Code     string `json:"detail"`
	Upstream string `json:"upstream,omitempty"`
}

func (e *PreviewFailure) Error() string { return e.Code }

func (p SourcePreview) Run(ctx context.Context, raw []byte) (PreviewResult, error) {
	var out PreviewResult
	c, err := ParseConfig(raw)
	if err != nil {
		return out, err
	}
	if len(c.Sources) != 1 {
		return out, invalid("sources", "expected exactly one source")
	}
	s, err := p.Resolve(ctx, c)
	if err != nil {
		return out, err
	}
	in := fetch.Input{Tracker: c.Name, Source: s}
	for _, ch := range c.Sources[0].Channels {
		in.Channels = append(in.Channels, fetch.Channel{Name: ch.Name, Key: ch.Key, Type: val(ch.Type), Include: val(ch.Include), Exclude: val(ch.Exclude), Enabled: *ch.Enabled})
	}
	// A registry reader keeps probe history. Never share it across drafts or with workers.
	read := p.NewReader()
	result, err := read(ctx, in)
	if err != nil {
		return out, &PreviewFailure{Code: "fetch_failed"}
	}
	secrets := previewSecrets(s.Credential)
	if f := result.Failure; f != nil {
		failure := &PreviewFailure{Code: f.Code}
		if upstream := f.Upstream.Public(secrets...); upstream != nil {
			failure.Upstream = upstream.Message
		}
		return out, failure
	}
	if result.Warning {
		out.Warning = "changelog_unavailable"
	}
	items := result.Batch.Items
	out.Items = make([]PreviewItem, 0, len(items))
	for _, v := range items {
		item := PreviewItem{Tag: v.Tag, Version: v.Version, Prerelease: v.Prerelease, Body: val(v.Body)}
		if s.Kind == "container" || s.Kind == "helm" {
			item.Digest = v.Identity()
		}
		// Successful responses can also echo request credentials.
		for _, secret := range secrets {
			if secret != "" && (strings.Contains(item.Tag, secret) || strings.Contains(item.Version, secret) || strings.Contains(item.Digest, secret) || strings.Contains(item.Body, secret)) {
				return PreviewResult{}, &PreviewFailure{Code: "upstream_invalid_response"}
			}
		}
		out.Items = append(out.Items, item)
	}
	channels := in.Channels
	if len(channels) == 0 {
		channels = []fetch.Channel{{Enabled: true}}
		if s.Kind != "container" {
			channels[0].Type = "release"
		}
	}
	for _, ch := range channels {
		if !ch.Enabled {
			continue
		}
		d, err := selection.Decide(items, s.Kind, ch.Type, ch.Include, ch.Exclude, false)
		if err != nil {
			return PreviewResult{}, invalid("release_channels", "channel selection failed")
		}
		if d.Winner >= 0 {
			tag := items[d.Winner].Tag
			if len(channels) > 1 {
				if out.SelectedByChannel == nil {
					out.SelectedByChannel = make(map[string]string)
				}
				out.SelectedByChannel[ch.Name] = tag
			}
			if out.Selected == "" {
				out.Selected = tag
			}
			if d.State == "pending" {
				out.Warning = d.Reason
			}
		}
	}
	return out, nil
}

func previewSecrets(c *discovery.Credential) []string {
	if c == nil {
		return nil
	}
	password := strings.TrimSpace(c.Password)
	if password == "" {
		password = strings.TrimSpace(c.Token)
	}
	basic := c.Token
	if user := strings.TrimSpace(c.Username); user != "" {
		basic = user + ":" + password
	}
	_, pass, _ := strings.Cut(basic, ":")
	return []string{c.Token, password, pass, base64.StdEncoding.EncodeToString([]byte(basic))}
}
