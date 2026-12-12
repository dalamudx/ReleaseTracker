// Package discovery holds the inputs for a single configured source, before channel selection.
package discovery

import "time"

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
