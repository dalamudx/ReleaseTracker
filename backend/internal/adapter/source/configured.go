package source

import (
	"context"
	"errors"
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
)

func FetchGitHub(ctx context.Context, s discovery.Source, transport http.RoundTripper, include func(GitHubRelease) bool) ([]GitHubRelease, error) {
	if s.Kind != "github" {
		return nil, errors.New("wrong_source_type")
	}
	g := GitHub{Repo: s.Repo, Mode: s.Mode, Instance: s.Instance, TagsOnly: s.TagsOnly, AllowRedirects: s.AllowRedirects, Transport: transport, Timeout: s.Timeout}
	if s.Credential != nil {
		g.Token = s.Credential.Token
	}
	return g.Fetch(ctx, s.Limit, s.FallbackTags, include)
}
