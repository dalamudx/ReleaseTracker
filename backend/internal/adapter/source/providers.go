package source

import (
	"cmp"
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
	base, web := strings.TrimRight(s.Repo, "/"), ""
	timeout := 10 * time.Second
	accept := ""
	if s.Kind == "helm" {
		if s.Chart == "" {
			return nil, errors.New("missing_chart")
		}
	} else {
		var err error
		base, web, err = forgeEndpoints(s)
		if err != nil {
			return nil, err
		}
		if s.Kind != "gitlab" {
			accept = "application/json"
			timeout = 15 * time.Second
		}
	}
	if s.Timeout > 0 {
		timeout = s.Timeout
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
	return forgeReleases(ctx, s, base, web, get, include)
}

// Lists and changelogs must use the same repository and credential origin.
func forgeEndpoints(s discovery.Source) (api, web string, err error) {
	base := strings.TrimRight(s.Instance, "/")
	if s.Kind == "gitlab" {
		base = cmp.Or(base, "https://gitlab.com")
		parts := strings.Split(s.Project, "/")
		for i, p := range parts {
			if strings.TrimSpace(p) == "" || p == "." || p == ".." {
				return "", "", errProviderURL
			}
			parts[i] = url.PathEscape(p)
		}
		return base + "/api/v4/projects/" + url.PathEscape(s.Project), base + "/" + strings.Join(parts, "/"), nil
	}
	switch s.Kind {
	case "gitea", "forgejo":
		web = cmp.Or(base, "https://gitea.com")
		if s.Kind == "forgejo" {
			web = cmp.Or(base, "https://codeberg.org")
		}
		api = web + "/api/v1/repos"
	case "gitee":
		api, web = "https://gitee.com/api/v5/repos", "https://gitee.com"
	case "gitcode":
		api, web = "https://api.gitcode.com/api/v5/repos", "https://gitcode.com"
	case "cnb":
		api, web = "https://api.cnb.cool", "https://cnb.cool"
	default:
		return "", "", errors.New("unsupported_source_type")
	}
	parts := strings.Split(s.Repo, "/")
	if len(parts) < 2 || len(parts) > 2 && s.Kind != "cnb" {
		return "", "", errProviderURL
	}
	for _, p := range parts {
		if !repoPart(p) {
			return "", "", errProviderURL
		}
	}
	path := "/" + s.Repo
	if s.Kind == "cnb" {
		path += "/-"
	}
	return api + path, web + path, nil
}

func providerReader(ctx context.Context, s discovery.Source, base, accept string, timeout time.Duration, wire http.RoundTripper) (func(string) ([]byte, error), error) {
	u, err := url.Parse(base)
	token := ""
	if s.Credential != nil {
		token = s.Credential.Token
	}
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && (s.Credential != nil || u.Scheme != "http")) {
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
			case "gitea", "forgejo":
				req.Header.Set("Authorization", "token "+token)
			case "helm":
				req.Header.Set("Authorization", registryHeader(token))
			case "github", "gitee", "gitcode", "cnb":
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
			if user, password, basic := strings.Cut(token, ":"); s.Kind == "helm" && basic {
				encoded := strings.TrimPrefix(req.Header.Get("Authorization"), "Basic ")
				return nil, httpFailure(resp, time.Now(), token, user, password, encoded)
			}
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

// A release target may be a branch name rather than a commit ID.
func releaseCommit(ref *string) *string {
	if ref == nil || (len(*ref) != 40 && len(*ref) != 64) || strings.Trim(*ref, "0123456789abcdefABCDEF") != "" {
		return nil
	}
	return ref
}

func forgeReleases(ctx context.Context, s discovery.Source, api, web string, get func(string) ([]byte, error), include func(discovery.Release) bool) ([]discovery.Release, error) {
	pageSize := min(100, s.Limit)
	page := "?per_page=" + strconv.Itoa(pageSize)
	tagURL := api + "/tags" + page
	releaseLink, tagLink := web+"/releases/tag/", web+"/tree/"
	switch s.Kind {
	case "gitea", "forgejo":
		pageSize = min(50, s.Limit)
		page = "?limit=" + strconv.Itoa(pageSize)
		tagURL = api + "/tags" + page
		tagLink = web + "/src/tag/"
	case "gitlab":
		tagURL = api + "/repository/tags" + page + "&order_by=version"
		tagLink = web + "/-/tags/"
	case "gitee", "gitcode":
		page += "&direction=desc"
		if s.Kind == "gitee" {
			tagURL += "&sort=updated&direction=desc"
		} else {
			releaseLink = web + "/releases/"
		}
	case "cnb":
		page = "?page_size=" + strconv.Itoa(pageSize)
		tagURL = api + "/git/tags" + page
	}
	fetchList := func(endpoint string) ([]json.RawMessage, error) {
		var list []json.RawMessage
		for n := 1; len(list) < s.Limit; n++ {
			target := endpoint
			if s.Kind != "gitlab" || n > 1 {
				target += "&page=" + strconv.Itoa(n)
			}
			raw, e := get(target)
			if e != nil {
				return nil, e
			}
			var batch []json.RawMessage
			if json.Unmarshal(raw, &batch) != nil || batch == nil {
				return nil, errProviderPayload
			}
			// Keep page size fixed; the depth applies before channel filtering.
			list = append(list, batch[:min(len(batch), s.Limit-len(list))]...)
			if len(batch) < pageSize {
				break
			}
		}
		return list, nil
	}
	var list []json.RawMessage
	if !s.TagsOnly {
		var err error
		list, err = fetchList(api + "/releases" + page)
		if err != nil {
			return nil, err
		}
	}
	rows := []discovery.Release{}
	for _, raw := range list {
		var v struct {
			Tag               string `json:"tag_name"`
			Name              string
			Published         string  `json:"published_at"`
			Released          string  `json:"released_at"`
			Target            *string `json:"target_commitish"`
			TagCommit         *string `json:"tag_commitish"`
			Created           string  `json:"created_at"`
			Status            string  `json:"release_status"`
			Prerelease, Draft bool
			Body, Description *string
			Commit            map[string]json.RawMessage
		}
		if json.Unmarshal(raw, &v) != nil {
			return nil, errProviderPayload
		}
		if v.Draft || v.Status == "draft" {
			continue
		}
		if v.Tag == "" {
			return nil, errProviderPayload
		}
		tag := url.PathEscape(v.Tag)
		r := release(v.Tag, v.Name, releaseLink+tag, v.Prerelease || v.Status == "pre", v.Body, v.Published)
		r.Commit = releaseCommit(v.Target)
		if r.Published == nil {
			r.PublishedSource = nil
		}
		r.SourceCreated = sourceDate(v.Created)
		switch s.Kind {
		case "cnb":
			r.Commit = releaseCommit(v.TagCommit)
		case "gitlab":
			r = release(v.Tag, v.Name, web+"/-/releases/"+tag, false, v.Description, v.Released)
			if len(v.Commit) == 0 {
				data, detailErr := get(api + "/repository/tags/" + tag)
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
		if include(r) {
			rows = append(rows, r)
		}
	}
	if len(rows) > 0 || !s.TagsOnly && !s.FallbackTags {
		return rows, nil
	}
	list, e := fetchList(tagURL)
	if e != nil {
		return nil, e
	}
	for _, raw := range list {
		var v struct {
			Name    string
			Message *string
			Tagger  struct{ Date string }
			Commit  struct {
				SHA, ID, Created, Date string
				Committed              string `json:"committed_date"`
				Authored               string `json:"authored_date"`
				Commit                 struct {
					Committer, Author struct{ Date string }
				}
			}
		}
		if json.Unmarshal(raw, &v) != nil || v.Name == "" {
			return nil, errProviderPayload
		}
		c := v.Commit
		r := discovery.Release{Name: v.Name, Tag: v.Name, Version: v.Name, URL: tagLink + url.PathEscape(v.Name), Commit: nonempty(cmp.Or(c.SHA, c.ID)), SourceCreated: sourceDate(c.Created)}
		switch s.Kind {
		case "gitee", "gitcode":
			r.Body = v.Message
			r.SourceCreated = sourceDate(cmp.Or(v.Tagger.Date, c.Date))
		case "cnb":
			r.SourceCreated = sourceDate(cmp.Or(c.Commit.Committer.Date, c.Commit.Author.Date))
		case "gitlab":
			r.Body = v.Message
			r.Commit = nonempty(c.ID)
			r.SourceCreated = sourceDate(cmp.Or(c.Committed, c.Authored))
		}
		if include(r) {
			rows = append(rows, r)
		}
	}
	return rows, nil
}
