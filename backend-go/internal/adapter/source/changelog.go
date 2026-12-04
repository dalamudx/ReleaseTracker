package source

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
)

// ApplyReleaseNotes changes notes only. A missing file is a per-release warning, not a failed scan.
func ApplyReleaseNotes(ctx context.Context, s discovery.Source, rows []discovery.Release, wire http.RoundTripper) ([]error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.Notes.Source == "" || s.Notes.Source == "release_notes" {
		return nil, nil
	}
	if s.Notes.Source != "custom_changelog" {
		return nil, errors.New("invalid_release_notes_source")
	}
	var warnings []error
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := &rows[i]
		r.Body, r.Changelog = nil, nil
		if s.Key == "" || s.Key != s.Notes.SourceKey {
			continue
		}
		body, err := fetchNotes(ctx, s, *r, wire)
		if err != nil {
			if e := ctx.Err(); e != nil {
				return nil, e
			}
			warnings = append(warnings, err)
			continue
		}
		r.Body = &body
	}
	return warnings, nil
}
func fetchNotes(ctx context.Context, s discovery.Source, r discovery.Release, wire http.RoundTripper) (string, error) {
	n := s.Notes
	tmpl := n.Path
	if tmpl == "" {
		tmpl = "CHANGELOG.md"
	}
	path, err := discovery.RenderNotesTemplate(tmpl, r)
	if err != nil {
		return "", err
	}
	escape := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	segments := strings.Split(path, "/")
	for i, p := range segments {
		if p == "." || p == ".." {
			return "", errors.New("invalid_changelog_path")
		}
		segments[i] = escape(p)
	}
	ref := n.Ref
	switch n.RefStrategy {
	case "", "default_branch":
		ref = ""
	case "configured_ref":
		if ref == "" {
			return "", errors.New("missing_changelog_ref")
		}
	case "release_tag":
		ref = r.Tag
	default:
		return "", errors.New("invalid_changelog_ref_strategy")
	}
	base := strings.TrimRight(s.Instance, "/")
	var route, accept string
	switch s.Kind {
	case "gitlab":
		if base == "" {
			base = "https://gitlab.com"
		}
		for _, p := range strings.Split(s.Project, "/") {
			if strings.TrimSpace(p) == "" || p == "." || p == ".." {
				return "", errProviderURL
			}
		}
		route = "/api/v4/projects/" + escape(s.Project) + "/repository/files/" + escape(path) + "/raw"
		accept = "*/*"
		if ref == "" {
			ref = "HEAD"
		}
	case "github", "gitea":
		parts := strings.Split(s.Repo, "/")
		if len(parts) != 2 || !repoPart(parts[0]) || !repoPart(parts[1]) {
			return "", errProviderURL
		}
		p := strings.Join(segments, "/")
		if s.Kind == "github" {
			base = githubAPI
			accept = "application/vnd.github.raw+json"
			route = "/repos/" + s.Repo + "/contents/" + p
		} else {
			if base == "" {
				base = "https://gitea.com"
			}
			accept = "text/plain"
			route = "/api/v1/repos/" + s.Repo + "/raw/" + p
		}
	default:
		return "", errors.New("unsupported_changelog_source")
	}
	if ref != "" {
		route += "?ref=" + url.QueryEscape(ref)
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	get, err := providerReader(ctx, s, base, accept, timeout, wire)
	if err != nil {
		return "", err
	}
	raw, err := get(base + route)
	if err != nil {
		return "", err
	}
	return n.Extract(string(raw), r)
}
