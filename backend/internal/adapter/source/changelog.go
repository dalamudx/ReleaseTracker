package source

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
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
	if !discovery.IsGit(s.Kind) {
		return "", errors.New("unsupported_changelog_source")
	}
	var base, route, accept string
	encoded := false
	if s.Kind == "github" {
		parts := strings.Split(s.Repo, "/")
		if len(parts) != 2 || !repoPart(parts[0]) || !repoPart(parts[1]) {
			return "", errProviderURL
		}
		base, _, err = githubEndpoints(s.Instance)
	} else {
		base, _, err = forgeEndpoints(s)
	}
	if err != nil {
		return "", err
	}
	p := strings.Join(segments, "/")
	switch s.Kind {
	case "github":
		accept = "application/vnd.github.raw+json"
		route = "/repos/" + s.Repo + "/contents/" + p
	case "gitlab":
		route = "/repository/files/" + escape(path) + "/raw"
		accept = "*/*"
		if ref == "" {
			ref = "HEAD"
		}
	case "gitea", "forgejo":
		accept = "text/plain"
		route = "/raw/" + p
	case "gitee", "gitcode", "cnb":
		encoded = true
		accept = "application/json"
		route = "/contents/" + p
		if s.Kind == "cnb" {
			route = "/git" + route
		}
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
	if encoded {
		var file struct{ Encoding, Content string }
		if json.Unmarshal(raw, &file) != nil || file.Encoding != "base64" {
			return "", errProviderPayload
		}
		raw, err = base64.StdEncoding.DecodeString(file.Content)
		if err != nil {
			return "", errProviderPayload
		}
	}
	return n.Extract(string(raw), r)
}
