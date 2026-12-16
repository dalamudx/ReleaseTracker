package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
)

const githubAPI = "https://api.github.com"
const sourceBodyLimit = 32 << 20

type GitHubRelease = discovery.Release

type GitHub struct {
	Repo, Mode, Token, Instance string
	TagsOnly                    bool
	Transport                   http.RoundTripper
	Timeout                     time.Duration
}

var errGitHubPayload = errors.New("github_invalid_response")

func githubEndpoints(instance string) (api, web string, err error) {
	web, err = discovery.GitHubInstance(instance)
	if err != nil {
		return "", "", errProviderURL
	}
	if web == "https://github.com" {
		return githubAPI, web, nil
	}
	return web + "/api/v3", web, nil
}

type githubClient struct {
	GitHub
	api, web    *url.URL
	owner, name string
}

func (g *githubClient) request(ctx context.Context, endpoint string, query any, out any) error {
	method := http.MethodGet
	var body io.Reader
	if query != nil {
		data, err := json.Marshal(query)
		if err != nil {
			return errGitHubPayload
		}
		body = bytes.NewReader(data)
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil || !sameRegistryOrigin(g.api, req.URL) {
		return errProviderURL
	}
	if query != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if g.Token != "" {
		req.Header.Set("Authorization", "Bearer "+g.Token)
	}
	timeout := g.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	client := http.Client{Transport: g.Transport, Timeout: timeout, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if !sameRegistryOrigin(g.api, next.URL) || len(via) >= 10 {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return transportFailure(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return httpFailure(resp, time.Now(), g.Token)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, sourceBodyLimit+1))
	if err != nil || len(raw) > sourceBodyLimit || json.Unmarshal(raw, out) != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errGitHubPayload
	}
	if graph, ok := out.(*graphResponse); ok && len(graph.Errors) > 0 {
		first := graph.Errors[0]
		kind := "github_graphql_error"
		switch first.Type {
		case "NOT_FOUND":
			if len(first.Path) == 1 && first.Path[0] == "repository" {
				kind = "github_repository_not_found"
			}
		case "FORBIDDEN":
			kind = "github_access_denied"
		case "RATE_LIMITED":
			kind = "github_rate_limited"
		}
		d := discovery.UpstreamError{Status: resp.StatusCode, Code: first.Type, Message: first.Message}
		return &HTTPFailure{Status: resp.StatusCode, kind: kind, diagnostic: d.Public(g.Token)}
	}
	return nil
}

func sourceDate(s string) *time.Time {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			t = t.UTC()
			return &t
		}
	}
	return nil
}
func nonempty(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}
func release(tag, name, link string, pre bool, body *string, published string) GitHubRelease {
	if name == "" {
		name = tag
	}
	source := "upstream_release"
	return GitHubRelease{Name: name, Tag: tag, Version: tag, URL: link, Prerelease: pre, Body: body, Published: sourceDate(published), PublishedSource: &source}
}
func (g *githubClient) tag(tag string, sha *string, body, date string) GitHubRelease {
	return GitHubRelease{Name: tag, Tag: tag, Version: tag, URL: g.web.String() + "/" + g.Repo + "/releases/tag/" + url.PathEscape(tag), Body: &body, Commit: sha, SourceCreated: sourceDate(date)}
}

// Fetch applies the caller's channel predicate before deciding whether tags are needed.
// As in 1.1.19, modes are explicit: a failed API is not retried via a different API.
func (g GitHub) Fetch(ctx context.Context, limit int, fallback bool, include func(GitHubRelease) bool) ([]GitHubRelease, error) {
	owner, name, ok := strings.Cut(g.Repo, "/")
	if !ok || !repoPart(owner) || !repoPart(name) || limit <= 0 {
		return nil, errors.New("invalid_github_source")
	}
	if include == nil {
		return nil, errors.New("missing_github_channel_predicate")
	}
	api, web, err := githubEndpoints(g.Instance)
	if err != nil {
		return nil, err
	}
	client := githubClient{GitHub: g, owner: owner, name: name}
	if client.api, err = url.Parse(api); err != nil {
		return nil, errProviderURL
	}
	if client.web, err = url.Parse(web); err != nil {
		return nil, errProviderURL
	}
	fetch := client.rest
	if g.Mode == "graphql_first" {
		if g.Token == "" {
			return nil, errors.New("github_token_required")
		}
		fetch = client.graph
	} else if g.Mode != "rest_first" {
		return nil, errors.New("unsupported_github_fetch_mode")
	}
	rows, err := fetch(ctx, limit, g.TagsOnly, include)
	if err != nil || g.TagsOnly || !fallback || len(rows) > 0 {
		return rows, err
	}
	return fetch(ctx, limit, true, include)
}
func repoPart(s string) bool {
	return s != "" && s != "." && s != ".." && strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.") == ""
}

func (g *githubClient) rest(ctx context.Context, limit int, tagsOnly bool, include func(GitHubRelease) bool) ([]GitHubRelease, error) {
	base := g.api.String() + "/repos/" + g.Repo
	page := "?per_page=" + strconv.Itoa(limit)
	if tagsOnly {
		return g.restTags(ctx, base+"/tags"+page, include)
	}
	var list []struct {
		Tag        string `json:"tag_name"`
		Name       string
		Link       string `json:"html_url"`
		Published  string `json:"published_at"`
		Prerelease bool
		Body       *string
	}
	if err := g.request(ctx, base+"/releases"+page, nil, &list); err != nil {
		return nil, err
	}
	if list == nil {
		return nil, errGitHubPayload
	}
	rows := []GitHubRelease{}
	for _, v := range list {
		link, err := url.Parse(v.Link)
		if v.Tag == "" || err != nil || !sameRegistryOrigin(g.web, link) {
			return nil, errGitHubPayload
		}
		r := release(v.Tag, v.Name, v.Link, v.Prerelease, v.Body, v.Published)
		var commit struct{ SHA string }
		if err := g.request(ctx, base+"/commits/"+url.PathEscape(v.Tag), nil, &commit); err == nil {
			r.Commit = nonempty(commit.SHA)
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		} else if errors.Is(err, errGitHubPayload) {
			return nil, err
		}
		if include(r) {
			rows = append(rows, r)
		}
	}
	return rows, nil
}

func (g *githubClient) restTags(ctx context.Context, endpoint string, include func(GitHubRelease) bool) ([]GitHubRelease, error) {
	var tags []struct {
		Name   string
		Commit struct{ SHA, URL string }
	}
	if err := g.request(ctx, endpoint, nil, &tags); err != nil {
		return nil, err
	}
	if tags == nil {
		return nil, errGitHubPayload
	}
	rows := []GitHubRelease{}
	for _, v := range tags {
		if v.Name == "" {
			return nil, errGitHubPayload
		}
		sha, msg, date := v.Commit.SHA, "", ""
		if v.Commit.URL != "" {
			var c struct {
				SHA    string
				Commit struct {
					Message   string
					Committer struct{ Date string }
				}
			}
			if err := g.request(ctx, v.Commit.URL, nil, &c); err == nil {
				sha, msg, date = c.SHA, c.Commit.Message, c.Commit.Committer.Date
			} else if ctx.Err() != nil {
				return nil, ctx.Err()
			} else if errors.Is(err, errGitHubPayload) {
				return nil, err
			}
		}
		r := g.tag(v.Name, nonempty(sha), msg, date)
		if include(r) {
			rows = append(rows, r)
		}
	}
	return rows, nil
}

const releaseQuery = `query ($owner:String!,$name:String!,$limit:Int!){repository(owner:$owner,name:$name){releases(first:$limit,orderBy:{field:CREATED_AT,direction:DESC}){nodes{name tagName description publishedAt isPrerelease url tagCommit{oid message}}}}}`
const tagsQuery = `query ($owner:String!,$name:String!,$limit:Int!){repository(owner:$owner,name:$name){refs(refPrefix:"refs/tags/",first:$limit,orderBy:{field:TAG_COMMIT_DATE,direction:DESC}){nodes{name target{__typename ... on Commit{oid message committedDate} ... on Tag{oid message target{__typename ... on Commit{oid message committedDate}}}}}}}}`

type graphTarget struct {
	Kind                        string `json:"__typename"`
	OID, Message, CommittedDate string
	Target                      *graphTarget
}
type graphRepo struct {
	Releases struct {
		Nodes []struct {
			Name, TagName, PublishedAt, URL string
			IsPrerelease                    bool
			Description                     *string
			TagCommit                       *graphTarget
		}
	}
	Refs struct {
		Nodes []struct {
			Name   string
			Target graphTarget
		}
	}
}

type graphResponse struct {
	Errors []struct {
		Type, Message string
		Path          []any
	}
	Data struct{ Repository *graphRepo }
}

func (g *githubClient) graph(ctx context.Context, limit int, tagsOnly bool, include func(GitHubRelease) bool) ([]GitHubRelease, error) {
	query := releaseQuery
	if tagsOnly {
		query = tagsQuery
	}
	endpoint := strings.TrimSuffix(g.api.String(), "/v3") + "/graphql"
	variables := map[string]any{"owner": g.owner, "name": g.name, "limit": limit}
	var out graphResponse
	if err := g.request(ctx, endpoint, map[string]any{"query": query, "variables": variables}, &out); err != nil {
		return nil, err
	}
	repo := out.Data.Repository
	if repo == nil {
		return nil, errGitHubPayload
	}
	if tagsOnly {
		return g.graphTags(repo, include)
	}
	if repo.Releases.Nodes == nil {
		return nil, errGitHubPayload
	}
	rows := []GitHubRelease{}
	for _, v := range repo.Releases.Nodes {
		link, err := url.Parse(v.URL)
		if v.TagName == "" || err != nil || !sameRegistryOrigin(g.web, link) {
			return nil, errGitHubPayload
		}
		r := release(v.TagName, v.Name, v.URL, v.IsPrerelease, v.Description, v.PublishedAt)
		if c := v.TagCommit; c != nil {
			r.Commit = nonempty(c.OID)
			if r.Body == nil || *r.Body == "" {
				r.Body = &c.Message
			}
		}
		if include(r) {
			rows = append(rows, r)
		}
	}
	return rows, nil
}

func (g *githubClient) graphTags(repo *graphRepo, include func(GitHubRelease) bool) ([]GitHubRelease, error) {
	if repo.Refs.Nodes == nil {
		return nil, errGitHubPayload
	}
	rows := []GitHubRelease{}
	for _, v := range repo.Refs.Nodes {
		if v.Name == "" {
			return nil, errGitHubPayload
		}
		target := &v.Target
		msg := ""
		if target.Kind == "Tag" {
			msg = target.Message
			target = target.Target
		} else if target.Kind == "Commit" {
			msg = target.Message
		}
		var sha *string
		var date string
		if target != nil && target.Kind == "Commit" {
			sha = nonempty(target.OID)
			date = target.CommittedDate
		}
		r := g.tag(v.Name, sha, msg, date)
		if include(r) {
			rows = append(rows, r)
		}
	}
	return rows, nil
}
