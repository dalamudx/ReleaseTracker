package source

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var packageToken = regexp.MustCompile(`^(?:gh[pous]_|github_pat_)[A-Za-z0-9_]+$`)

func providerTime(raw json.RawMessage) *time.Time {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return registryDate(s)
	}
	var n float64
	if json.Unmarshal(raw, &n) == nil && n > 0 && n < 253402300800 {
		sec, frac := math.Modf(n)
		t := time.Unix(int64(sec), int64(frac*1e9)).UTC()
		return &t
	}
	return nil
}
func keepDate(dst **time.Time, src *time.Time) {
	if src != nil {
		*dst = src
	}
}

// Enrich adds provider evidence for a single source. Previous observations must belong to
// that same source; a moved tag never inherits dates from its previous digest.
func (r *RegistryScan) Enrich(ctx context.Context, rows []RegistryObservation, previous map[string]RegistryObservation) error {
	candidates := make([]*RegistryObservation, 0, len(rows))
	for i := range rows {
		v := &rows[i]
		if !sha256Digest.MatchString(v.Digest) || !registryTag.MatchString(v.Tag) {
			continue
		}
		if old, ok := previous[v.Tag]; ok && old.Tag == v.Tag && strings.EqualFold(old.Digest, v.Digest) {
			if v.Pushed == nil {
				v.Pushed = old.Pushed
			}
			if v.Registered == nil {
				v.Registered = old.Registered
			}
			if v.Modified == nil {
				v.Modified = old.Modified
			}
		}
		candidates = append(candidates, v)
	}
	if len(candidates) == 0 {
		return ctx.Err()
	}
	budget := 10
	limited, cancel := context.WithTimeout(ctx, min(r.client.Timeout, 5*time.Second))
	defer cancel()
	get := func(origin *url.URL, path string, h http.Header, out any) bool {
		if budget == 0 || limited.Err() != nil {
			return false
		}
		reqCtx, stop := context.WithTimeout(limited, 2*time.Second)
		defer stop()
		if h == nil {
			h = http.Header{}
		}
		h.Set("Accept", "application/json")
		res, err := r.request(reqCtx, origin, http.MethodGet, origin.String()+path, h, &budget)
		if err != nil {
			budget = 0
			return false
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			switch res.StatusCode {
			case 401, 403, 429:
				budget = 0
			}
			return false
		}
		return readRegistryJSON(res, out) == nil
	}
	user, repo, split := strings.Cut(r.image, "/")
	if r.provider == "github" {
		token := r.configured
		if _, pass, ok := strings.Cut(token, ":"); ok {
			token = pass
		}
		token = strings.TrimSpace(token)
		if !split || !packageToken.MatchString(token) {
			return ctx.Err()
		}
		origin, _ := url.Parse(githubAPI)
		h := authorization("Bearer " + token)
		h.Set("X-GitHub-Api-Version", "2022-11-28")
		var owner struct{ Login, Type string }
		if !get(origin, "/users/"+url.PathEscape(user), h, &owner) || !strings.EqualFold(user, owner.Login) {
			return ctx.Err()
		}
		kind := map[string]string{"Organization": "orgs", "User": "users"}[owner.Type]
		if kind == "" {
			return ctx.Err()
		}
		for page := 1; budget > 0 && len(candidates) > 0; page++ {
			var versions []struct {
				Name     string
				Created  json.RawMessage `json:"created_at"`
				Metadata struct{ Container struct{ Tags []string } }
			}
			path := "/" + kind + "/" + url.PathEscape(user) + "/packages/container/" + url.PathEscape(repo) + "/versions?per_page=100&page=" + strconv.Itoa(page)
			if !get(origin, path, h, &versions) {
				break
			}
			for _, version := range versions {
				candidates = slices.DeleteFunc(candidates, func(v *RegistryObservation) bool {
					if strings.EqualFold(version.Name, v.Digest) && slices.Contains(version.Metadata.Container.Tags, v.Tag) {
						keepDate(&v.Registered, providerTime(version.Created))
						return true
					}
					return false
				})
			}
			if len(versions) < 100 {
				break
			}
		}
		return ctx.Err()
	}
	for _, v := range candidates {
		if budget == 0 || limited.Err() != nil {
			break
		}
		switch r.provider {
		case "hub":
			if !split || strings.Contains(repo, "/") {
				return ctx.Err()
			}
			origin, _ := url.Parse("https://hub.docker.com")
			var data struct {
				Name, Digest string
				Pushed       json.RawMessage `json:"tag_last_pushed"`
			}
			if get(origin, "/v2/namespaces/"+user+"/repositories/"+repo+"/tags/"+url.PathEscape(v.Tag), nil, &data) && data.Name == v.Tag && strings.EqualFold(data.Digest, v.Digest) {
				keepDate(&v.Pushed, providerTime(data.Pushed))
			}
		case "quay":
			var data struct {
				Tags []struct {
					Name     string
					Digest   string          `json:"manifest_digest"`
					Start    json.RawMessage `json:"start_ts"`
					Modified json.RawMessage `json:"last_modified"`
				}
			}
			if get(r.origin, "/api/v1/repository/"+r.image+"/tag/?onlyActiveTags=true&specificTag="+url.QueryEscape(v.Tag), authorization(registryHeader(r.configured)), &data) {
				for _, tag := range data.Tags {
					if tag.Name == v.Tag && strings.EqualFold(tag.Digest, v.Digest) {
						keepDate(&v.Registered, providerTime(tag.Start))
						keepDate(&v.Modified, providerTime(tag.Modified))
						break
					}
				}
			}
		case "harbor":
			if !split {
				return ctx.Err()
			}
			var data struct {
				Digest string
				Pushed json.RawMessage `json:"push_time"`
				Tags   []struct{ Name string }
			}
			if get(r.origin, "/api/v2.0/projects/"+user+"/repositories/"+url.PathEscape(url.PathEscape(repo))+"/artifacts/"+url.QueryEscape(v.Digest)+"?with_tag=true", authorization(registryHeader(r.configured)), &data) && strings.EqualFold(data.Digest, v.Digest) {
				for _, tag := range data.Tags {
					if tag.Name == v.Tag {
						keepDate(&v.Pushed, providerTime(data.Pushed))
						break
					}
				}
			}
		default:
			return ctx.Err()
		}
	}
	return ctx.Err()
}
