package source

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
)

var errProviderPayload = errors.New("invalid_provider_response")
var errProviderURL = errors.New("invalid_provider_url")
var errProviderRequest = errors.New("provider_request_failed")

// HTTPFailure carries a bounded diagnostic, never the response body or URL.
type HTTPFailure struct {
	Status     int
	RetryAfter time.Duration
	kind       string
	diagnostic *discovery.UpstreamError
}

func (s *HTTPFailure) Error() string {
	if s.kind != "" {
		return s.kind
	}
	return "upstream_http_" + strconv.Itoa(s.Status)
}
func (s *HTTPFailure) Retryable() bool {
	switch s.Status {
	case 408, 425, 429, 500, 502, 503, 504:
		return true
	}
	return false
}
func httpFailure(r *http.Response, now time.Time, secrets ...string) *HTTPFailure {
	f := &HTTPFailure{Status: r.StatusCode, diagnostic: responseDiagnostic(r, secrets...)}
	if !f.Retryable() {
		return f
	}
	v := strings.TrimSpace(r.Header.Get("Retry-After"))
	if n, e := strconv.ParseFloat(v, 64); e == nil {
		if n > 0 && n < float64(math.MaxInt64)/float64(time.Second) {
			f.RetryAfter = time.Duration(n * float64(time.Second))
		} else if n >= float64(math.MaxInt64)/float64(time.Second) {
			f.RetryAfter = time.Duration(math.MaxInt64)
		}
	} else if at, e := http.ParseTime(v); e == nil {
		f.RetryAfter = max(0, at.Sub(now))
	}
	return f
}

// FetchReleases returns evidence only. A caller may select targets only from returned rows.
func FetchReleases(ctx context.Context, s discovery.Source, wire http.RoundTripper, include func(discovery.Release) bool) ([]discovery.Release, error) {
	if s.Limit <= 0 || include == nil {
		return nil, errors.New("invalid_source_policy")
	}
	if s.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.Timeout)
		defer cancel()
	}
	if s.Kind == "github" {
		return FetchGitHub(ctx, s, wire, include)
	}
	base, project := s.Instance, s.Repo
	timeout := 10 * time.Second
	switch s.Kind {
	case "gitlab":
		if base == "" {
			base = "https://gitlab.com"
		}
		project = s.Project
	case "gitea":
		if base == "" {
			base = "https://gitea.com"
		}
		timeout = 15 * time.Second
	case "helm":
		base = s.Repo
		if s.Chart == "" {
			return nil, errors.New("missing_chart")
		}
	default:
		return nil, errors.New("unsupported_source_type")
	}
	base = strings.TrimRight(base, "/")
	accept := ""
	if s.Kind == "gitea" {
		accept = "application/json"
	}
	get, err := providerReader(ctx, s, base, accept, timeout, wire)
	if err != nil {
		return nil, err
	}
	if s.Kind == "helm" {
		raw, err := get(base + "/index.yaml")
		if err != nil {
			return nil, err
		}
		return chartReleases(raw, base, s.Chart, s.Limit, include)
	}
	return forgeReleases(ctx, s, base, project, get, include)
}

func providerReader(ctx context.Context, s discovery.Source, base, accept string, timeout time.Duration, wire http.RoundTripper) (func(string) ([]byte, error), error) {
	u, err := url.Parse(base)
	token := ""
	if s.Credential != nil {
		token = s.Credential.Token
	}
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && (token != "" || u.Scheme != "http")) {
		return nil, errProviderURL
	}
	client := http.Client{Transport: wire, Timeout: timeout, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if token == "" || len(via) > 5 || !sameRegistryOrigin(u, next.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	return func(endpoint string) ([]byte, error) {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if e != nil {
			return nil, errProviderURL
		}
		if token != "" && !sameRegistryOrigin(u, req.URL) {
			return nil, errProviderURL
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if s.Kind == "github" {
			req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		}
		if token != "" {
			switch s.Kind {
			case "gitlab":
				req.Header.Set("PRIVATE-TOKEN", token)
			case "gitea":
				req.Header.Set("Authorization", "token "+token)
			case "helm", "github":
				req.Header.Set("Authorization", "Bearer "+token)
			}
		}
		resp, e := client.Do(req)
		if e != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, transportFailure(e)
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 && resp.StatusCode < 400 && token != "" {
			return nil, errProviderURL
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, httpFailure(resp, time.Now(), token)
		}
		data, e := io.ReadAll(io.LimitReader(resp.Body, sourceBodyLimit+1))
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if e != nil {
			return nil, errProviderRequest
		}
		if len(data) > sourceBodyLimit {
			return nil, errProviderPayload
		}
		return data, nil
	}, nil
}

func forgeReleases(ctx context.Context, s discovery.Source, base, project string, get func(string) ([]byte, error), include func(discovery.Release) bool) ([]discovery.Release, error) {
	parts := strings.Split(project, "/")
	for i, p := range parts {
		if p == "" || p == "." || p == ".." {
			return nil, errProviderURL
		}
		parts[i] = url.PathEscape(p)
	}
	web := base + "/" + strings.Join(parts, "/")
	api := base + "/api/v1/repos/" + strings.Join(parts, "/")
	page := "?limit=" + strconv.Itoa(min(50, s.Limit)) + "&page=1"
	tagURL := api + "/tags" + page
	lab := s.Kind == "gitlab"
	if lab {
		api = base + "/api/v4/projects/" + url.PathEscape(project)
		page = "?per_page=" + strconv.Itoa(min(100, s.Limit))
		tagURL = api + "/repository/tags" + page + "&order_by=version"
	}
	fetchList := func(endpoint string) ([]json.RawMessage, error) {
		raw, e := get(endpoint)
		if e != nil {
			return nil, e
		}
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) != nil || list == nil {
			return nil, errProviderPayload
		}
		return list, nil
	}
	list, e := fetchList(api + "/releases" + page)
	var status *HTTPFailure
	if e != nil && !(lab && s.FallbackTags && (errors.As(e, &status) || errors.Is(e, errProviderRequest))) {
		return nil, e
	}
	rows := []discovery.Release{}
	for _, raw := range list {
		var v struct {
			Tag               string `json:"tag_name"`
			Name              string
			Published         string  `json:"published_at"`
			Released          string  `json:"released_at"`
			Target            *string `json:"target_commitish"`
			Prerelease        bool
			Body, Description *string
			Commit            map[string]json.RawMessage
		}
		if json.Unmarshal(raw, &v) != nil || v.Tag == "" {
			if lab {
				return nil, errProviderPayload
			}
			continue
		}
		r := release(v.Tag, v.Name, web+"/releases/tag/"+v.Tag, v.Prerelease, v.Body, v.Published)
		r.Commit = v.Target
		if lab {
			r = release(v.Tag, v.Name, web+"/-/releases/"+v.Tag, false, v.Description, v.Released)
			if len(v.Commit) == 0 {
				data, detailErr := get(api + "/repository/tags/" + url.PathEscape(v.Tag))
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				var detail struct{ Commit map[string]json.RawMessage }
				if detailErr == nil && json.Unmarshal(data, &detail) == nil {
					v.Commit = detail.Commit
				}
			}
			if id, ok := v.Commit["id"]; ok && json.Unmarshal(id, &r.Commit) != nil {
				return nil, errProviderPayload
			}
		}
		if include(r) && len(rows) < s.Limit {
			rows = append(rows, r)
		}
	}
	if len(rows) > 0 || !s.FallbackTags {
		return rows, nil
	}
	list, e = fetchList(tagURL)
	if e != nil {
		if !lab && ctx.Err() == nil {
			return rows, nil
		}
		return nil, e
	}
	for _, raw := range list {
		var v struct {
			Name    string
			Message *string
			Commit  struct {
				SHA, ID, Created string
				Committed        string `json:"committed_date"`
				Authored         string `json:"authored_date"`
			}
		}
		if json.Unmarshal(raw, &v) != nil || v.Name == "" {
			continue
		}
		c := v.Commit
		r := discovery.Release{Name: v.Name, Tag: v.Name, Version: v.Name, URL: web + "/src/tag/" + v.Name, Commit: nonempty(c.SHA), SourceCreated: sourceDate(c.Created)}
		if r.Commit == nil {
			r.Commit = nonempty(c.ID)
		}
		if lab {
			r.URL = web + "/-/tags/" + v.Name
			r.Body = v.Message
			r.Commit = nonempty(c.ID)
			date := c.Committed
			if date == "" {
				date = c.Authored
			}
			r.SourceCreated = sourceDate(date)
		}
		if include(r) {
			rows = append(rows, r)
			if len(rows) == s.Limit {
				break
			}
		}
	}
	return rows, nil
}
