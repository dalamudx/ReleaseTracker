package trackermgmt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/channelrule"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"
)

type Config struct {
	Name        string    `json:"name"`
	Enabled     bool      `json:"enabled"`
	Description *string   `json:"description"`
	Policy      string    `json:"changelog_policy"`
	Primary     string    `json:"primary_changelog_source_key"`
	Notes       Notes     `json:"release_notes"`
	Sources     []Source  `json:"sources"`
	Interval    int       `json:"interval"`
	Sort        string    `json:"version_sort_mode"`
	Limit       int       `json:"fetch_limit"`
	Timeout     int       `json:"fetch_timeout"`
	Fallback    bool      `json:"fallback_tags"`
	Mode        string    `json:"github_fetch_mode"`
	Channels    []Channel `json:"channels"`
}
type Notes struct {
	Source     string  `json:"source"`
	Key        *string `json:"changelog_source_key"`
	Path       string  `json:"path_template"`
	Strategy   string  `json:"ref_strategy"`
	Ref        *string `json:"ref"`
	Extraction string  `json:"extraction_mode"`
	Heading    *string `json:"version_heading_template"`
	Subheading *string `json:"subheading_prefix"`
}
type Source struct {
	ID         *int64                     `json:"id"`
	New        bool                       `json:"-"`
	Parent     *int64                     `json:"aggregate_tracker_id"`
	Key        string                     `json:"source_key"`
	Kind       string                     `json:"source_type"`
	Enabled    *bool                      `json:"enabled"`
	Credential *string                    `json:"credential_name"`
	Config     map[string]json.RawMessage `json:"source_config"`
	Channels   []Channel                  `json:"release_channels"`
	Rank       int                        `json:"source_rank"`
	Created    *string                    `json:"created_at"`
	Updated    *string                    `json:"updated_at"`
}

// An explicit null marks a new source even when the entire old list was replaced.
func (s *Source) UnmarshalJSON(raw []byte) error {
	type source Source
	var v struct {
		*source
		ID json.RawMessage `json:"id"`
	}
	v.source = (*source)(s)
	if err := strict(raw, &v); err != nil || v.ID == nil {
		return err
	}
	if err := json.Unmarshal(v.ID, &s.ID); err != nil {
		return err
	}
	s.New = s.ID == nil
	return nil
}

type Channel struct {
	Key     string  `json:"release_channel_key,omitempty"`
	Name    string  `json:"name"`
	Type    *string `json:"type"`
	Include *string `json:"include_pattern"`
	Exclude *string `json:"exclude_pattern"`
	Enabled *bool   `json:"enabled"`
}
type Invalid struct {
	Path    string
	Problem string
}

func (e *Invalid) Error() string     { return e.Path + ": " + e.Problem }
func invalid(path, msg string) error { return &Invalid{path, msg} }

var ErrDuplicate = errors.New("Tracker name already exists")
var ErrRename = errors.New("Renaming a tracker is not supported")
var ErrHistoryInUse = errors.New("Unfinished tasks still reference this tracker's history")

type ExecutorRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}
type BoundSources struct{ Executors []ExecutorRef }

func (e *BoundSources) Error() string {
	names := make([]string, len(e.Executors))
	for i, x := range e.Executors {
		names[i] = fmt.Sprintf("%s (#%d)", x.Name, x.ID)
	}
	return "Cannot remove sources referenced by executors: " + strings.Join(names, ", ") + ". Rebind or remove those references first."
}
func strict(raw []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("unexpected trailing data")
	}
	return nil
}
func val(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
func optional(s *string) *string {
	v := strings.TrimSpace(val(s))
	if v == "" {
		return nil
	}
	return &v
}
func normalizeChannels(cs []Channel, path string, source bool) error {
	keys := map[string]bool{}
	names := map[string]bool{}
	for i := range cs {
		c := &cs[i]
		loc := fmt.Sprintf("%s[%d]", path, i)
		c.Key = strings.TrimSpace(c.Key)
		if source && (keys[c.Key] || names[c.Name]) {
			return invalid(loc, "duplicate channel key or name")
		}
		keys[c.Key], names[c.Name] = true, true
		if source && c.Key == "" {
			return invalid(loc, "release_channel_key is required")
		}
		if !slices.Contains([]string{"stable", "beta", "prerelease", "canary"}, c.Name) || c.Type != nil && !slices.Contains([]string{"release", "prerelease"}, *c.Type) {
			return invalid(loc, "invalid channel name or type")
		}
		if c.Enabled == nil {
			on := true
			c.Enabled = &on
		}
		for _, p := range []**string{&c.Include, &c.Exclude} {
			if *p != nil {
				v := channelrule.Normalize(**p)
				*p = &v
			}
		}
		if _, err := channelrule.Compile(val(c.Include), val(c.Exclude)); err != nil {
			return invalid(loc, err.Error())
		}
	}
	return nil
}
func AcceptsCredential(sourceType, credentialType string) bool {
	if sourceType == "gitea" || sourceType == "forgejo" {
		return credentialType == "gitea" || credentialType == "forgejo"
	}
	if sourceType == "container" {
		return credentialType == "docker" || credentialType == "github" || credentialType == "gitlab"
	}
	return sourceType == credentialType
}
func repositoryPart(s string) bool {
	return s != "" && s != "." && s != ".." && strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.") == ""
}
func defaults() Notes {
	return Notes{Source: "release_notes", Path: "CHANGELOG.md", Strategy: "default_branch", Extraction: "version_section"}
}
func ParseConfig(body []byte) (Config, error) {
	c := Config{Enabled: true, Policy: "primary_source", Notes: defaults(), Interval: 360, Sort: "semver", Limit: 10, Timeout: 15, Mode: "rest_first"}
	if strict(body, &c) != nil {
		return c, invalid("body", "Invalid tracker configuration")
	}
	c.Name = strings.TrimSpace(c.Name)
	c.Primary = strings.TrimSpace(c.Primary)
	if c.Name == "" || c.Primary == "" || len(c.Sources) == 0 {
		return c, invalid("body", "name, primary_changelog_source_key and sources are required")
	}
	if c.Interval < 1 || int64(c.Interval) > int64((1<<63-1)/time.Minute) {
		return c, invalid("interval", "expected a positive number of minutes")
	}
	if c.Limit < 1 || c.Limit > 100 {
		return c, invalid("fetch_limit", "expected 1 to 100")
	}
	if c.Timeout < 1 || c.Timeout > 180 {
		return c, invalid("fetch_timeout", "expected 1 to 180 seconds")
	}
	if c.Sort == "published_at" {
		c.Sort = "semver"
	}
	if c.Sort != "semver" || c.Policy != "primary_source" || !slices.Contains([]string{"rest_first", "graphql_first"}, c.Mode) {
		return c, invalid("body", "invalid tracker policy")
	}
	if err := normalizeChannels(c.Channels, "channels", false); err != nil {
		return c, err
	}
	kinds := map[string]string{}
	active := map[string]bool{}
	for i := range c.Sources {
		s := &c.Sources[i]
		loc := fmt.Sprintf("sources[%d]", i)
		s.Key = strings.TrimSpace(s.Key)
		if s.Key == "" || kinds[s.Key] != "" {
			return c, invalid(loc, "empty or duplicate source key")
		}
		kinds[s.Key] = s.Kind
		if s.Enabled == nil {
			on := true
			s.Enabled = &on
		}
		if *s.Enabled {
			active[s.Key] = true
		}
		if s.Credential != nil {
			s.Credential = optional(s.Credential)
			if s.Credential == nil {
				return c, invalid(loc, "empty credential name")
			}
		}
		if s.Config == nil {
			s.Config = map[string]json.RawMessage{}
		}
		if embedded, ok := s.Config["release_channels"]; ok {
			if s.Channels == nil && strict(embedded, &s.Channels) != nil {
				return c, invalid(loc, "invalid embedded release_channels")
			}
			delete(s.Config, "release_channels")
		}
		if e := normalizeChannels(s.Channels, loc+".release_channels", true); e != nil {
			return c, e
		}
		var required, allowed []string
		switch s.Kind {
		case "github":
			required = []string{"repo"}
			allowed = []string{"fetch_mode", "instance"}
		case "gitlab":
			required = []string{"project"}
			allowed = []string{"instance"}
		case "gitea", "forgejo":
			required = []string{"repo"}
			allowed = []string{"instance"}
		case "gitee", "gitcode", "cnb":
			required = []string{"repo"}
		case "helm":
			required = []string{"repo", "chart"}
		case "container":
			required = []string{"image", "registry"}
			for _, k := range []string{"published_at_mode", "version_format", "metadata_credential_name"} {
				delete(s.Config, k)
			}
		default:
			return c, invalid(loc, "unsupported source type")
		}
		if discovery.IsGit(s.Kind) {
			allowed = append(allowed, "git_mode")
		}
		values := map[string]string{}
		for k, r := range s.Config {
			if k == "fallback_tags" && discovery.IsGit(s.Kind) {
				if string(r) != "true" && string(r) != "false" {
					return c, invalid(loc, "fallback_tags must be a boolean")
				}
				continue
			}
			var v string
			if (!slices.Contains(required, k) && !slices.Contains(allowed, k)) || json.Unmarshal(r, &v) != nil || strings.TrimSpace(v) == "" {
				return c, invalid(loc, "invalid source_config field")
			}
			values[k] = strings.TrimSpace(v)
			s.Config[k], _ = json.Marshal(values[k])
		}
		for _, k := range required {
			if values[k] == "" {
				return c, invalid(loc, "missing source_config."+k)
			}
		}
		if m := values["fetch_mode"]; m != "" && m != "rest_first" && m != "graphql_first" {
			return c, invalid(loc, "invalid fetch mode")
		}
		if m := values["git_mode"]; m != "" && m != "release_first" && m != "releases" && m != "tags" {
			return c, invalid(loc, "invalid git mode")
		}
		if s.Kind == "github" && values["instance"] != "" {
			base, err := discovery.GitHubInstance(values["instance"])
			if err != nil {
				return c, invalid(loc+".source_config.instance", err.Error())
			}
			s.Config["instance"], _ = json.Marshal(base)
		}
		if s.Kind == "cnb" {
			if !strings.Contains(values["repo"], "/") {
				return c, invalid(loc+".source_config.repo", "expected an organization and repository")
			}
			for part := range strings.SplitSeq(values["repo"], "/") {
				if !repositoryPart(part) {
					return c, invalid(loc+".source_config.repo", "expected a repository path")
				}
			}
		}
		if discovery.IsGit(s.Kind) && s.Kind != "gitlab" && s.Kind != "cnb" {
			owner, repo, ok := strings.Cut(values["repo"], "/")
			if !ok || !repositoryPart(owner) || !repositoryPart(repo) {
				return c, invalid(loc+".source_config.repo", "expected owner/repository")
			}
		}
		if s.Kind == "github" && s.Credential == nil && (values["fetch_mode"] == "graphql_first" || values["fetch_mode"] == "" && c.Mode == "graphql_first") {
			return c, invalid(loc+".credential_name", "GitHub GraphQL requires a credential")
		}
		if s.Kind == "gitlab" {
			for part := range strings.SplitSeq(values["project"], "/") {
				if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "?#:") {
					return c, invalid(loc+".source_config.project", "expected a project ID or path")
				}
			}
		}
		if s.Kind == "container" {
			host := strings.TrimSuffix(strings.TrimPrefix(values["registry"], "https://"), "/")
			u, err := url.Parse("https://" + host)
			if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
				return c, invalid(loc+".source_config.registry", "expected a registry host and optional port")
			}
			image := strings.TrimPrefix(strings.TrimPrefix(values["image"], "https://"), host+"/")
			for part := range strings.SplitSeq(image, "/") {
				if !repositoryPart(part) {
					return c, invalid(loc+".source_config.image", "expected an image path without tag or digest")
				}
			}
		}
		endpoint := values["instance"]
		if s.Kind == "helm" {
			endpoint = values["repo"]
		}
		if endpoint != "" {
			u, e := url.Parse(endpoint)
			if e != nil || (u.Scheme != "https" && (u.Scheme != "http" || s.Credential != nil)) || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
				return c, invalid(loc, "invalid repository URL; credentialed endpoints require HTTPS")
			}
		}
		for _, t := range []*string{s.Created, s.Updated} {
			if t != nil {
				if _, e := time.Parse(time.RFC3339Nano, *t); e != nil {
					if _, e = time.Parse("2006-01-02T15:04:05", *t); e != nil {
						return c, invalid(loc, "invalid source timestamp")
					}
				}
			}
		}
	}
	if len(active) > 0 && !active[c.Primary] {
		return c, invalid("primary_changelog_source_key", "select an enabled source")
	}
	if kinds[c.Primary] == "" {
		return c, invalid("primary_changelog_source_key", "unknown source")
	}
	n := &c.Notes
	n.Key = optional(n.Key)
	n.Ref = optional(n.Ref)
	n.Heading = optional(n.Heading)
	n.Subheading = optional(n.Subheading)
	n.Path = strings.TrimSpace(n.Path)
	if !slices.Contains([]string{"default_branch", "release_tag", "configured_ref"}, n.Strategy) || !slices.Contains([]string{"whole_file", "version_section", "version_section_from_subheading"}, n.Extraction) {
		return c, invalid("release_notes", "invalid extraction or ref strategy")
	}
	if n.Source == "release_notes" {
		c.Notes = defaults()
	} else if !active[val(n.Key)] {
		return c, invalid("release_notes.changelog_source_key", "select an enabled source")
	} else if n.Source != "custom_changelog" || !discovery.IsGit(kinds[val(n.Key)]) || n.Path == "" || n.Strategy == "configured_ref" && n.Ref == nil || n.Extraction == "version_section_from_subheading" && n.Subheading == nil {
		return c, invalid("release_notes", "invalid custom changelog configuration")
	}
	return c, nil
}
func (a Admin) Save(ctx context.Context, token string, name *string, raw []byte) (map[string]any, error) {
	var out map[string]any
	e := a.Store.AdminTransaction(ctx, func(access identity.Access, w Commands) error {
		if _, e := access.Read(ctx, token, true); e != nil {
			return e
		}
		c, e := ParseConfig(raw)
		if e != nil {
			return e
		}
		out, e = w.Save(ctx, name, c)
		return e
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}
func (a Admin) Delete(ctx context.Context, token, name string) (map[string]any, error) {
	var out map[string]any
	e := a.Store.AdminTransaction(ctx, func(access identity.Access, w Commands) error {
		if _, e := access.Read(ctx, token, true); e != nil {
			return e
		}
		var e error
		out, e = w.Delete(ctx, name)
		return e
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}
