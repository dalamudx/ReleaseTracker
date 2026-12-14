// Package discovery holds the inputs for a single configured source, before channel selection.
package discovery

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// UpstreamError contains only bounded public fields, never a request or response body.
type UpstreamError struct {
	Status  int    `json:"status,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

var upstreamCode = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)
var privateText = regexp.MustCompile(`(?i)://|[<>?@]|\b(?:bearer|basic)\s+|authorization|cookie|password|passwd|secret|token["' ]*[:=]|api[ _-]?key|github_pat_|gh[pousr]_|glpat-|[a-z0-9_+/=-]{40,}`)

// Reject suspect fields in full: replacing individual matches can leave fragments of credentials.
func (d *UpstreamError) Public(secrets ...string) *UpstreamError {
	if d == nil || d.Status < 100 || d.Status > 599 {
		return nil
	}
	safe := func(value string) bool {
		if !utf8.ValidString(value) || privateText.MatchString(value) || strings.IndexFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
			return false
		}
		for _, secret := range secrets {
			if secret != "" && strings.Contains(value, secret) {
				return false
			}
		}
		return true
	}
	out := &UpstreamError{Status: d.Status}
	if upstreamCode.MatchString(d.Code) && safe(d.Code) {
		out.Code = d.Code
	}
	if message := strings.TrimSpace(d.Message); len(message) <= 1024 && safe(message) {
		out.Message = message
	}
	return out
}

type Credential struct {
	Token, Username, Password string `json:"-"`
}

type Source struct {
	Kind, Repo, Instance, Project, Chart, Mode, Registry, Image, CredentialName string
	Key                                                                         string
	Notes                                                                       NotesConfig
	Credential                                                                  *Credential `json:"-"`
	Limit                                                                       int
	Timeout                                                                     time.Duration
	FallbackTags, AllowRedirects                                                bool
}

// Release is an upstream observation, not a selected target or an observation timestamp.
type Release struct {
	Name            string     `json:"name"`
	Tag             string     `json:"tag_name"`
	Version         string     `json:"version"`
	ChartVersion    *string    `json:"chart_version"`
	AppVersion      *string    `json:"app_version"`
	URL             string     `json:"url"`
	Prerelease      bool       `json:"prerelease"`
	Body            *string    `json:"body"`
	Changelog       *string    `json:"changelog_url"`
	Commit          *string    `json:"commit_sha"`
	Published       *time.Time `json:"published_at"`
	PublishedSource *string    `json:"published_at_source"`
	SourceCreated   *time.Time `json:"source_created_at"`
}
