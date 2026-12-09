package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
	"gopkg.in/yaml.v3"
)

func chartReleases(raw []byte, repo, chart string, limit int, include func(discovery.Release) bool) ([]discovery.Release, error) {
	var index struct{ Entries map[string]yaml.Node }
	if yaml.Unmarshal(raw, &index) != nil {
		return nil, errProviderPayload
	}
	rows := []discovery.Release{}
	node, ok := index.Entries[chart]
	if !ok {
		return rows, nil
	}
	var list []struct {
		Version, Digest, Created any
		App                      any `yaml:"appVersion"`
	}
	if node.Decode(&list) != nil || list == nil {
		return nil, errProviderPayload
	}
	for _, v := range list {
		tag, ok := v.Version.(string)
		if !ok || tag == "" {
			return nil, errProviderPayload
		}
		app := tag
		if v.App != nil && v.App != "" {
			app, ok = v.App.(string)
			if !ok {
				return nil, errProviderPayload
			}
		}
		// PyYAML converts an unquoted timestamp into a datetime, which the released parser rejects.
		created, _ := v.Created.(string)
		if _, isTime := v.Created.(time.Time); isTime {
			return nil, errProviderPayload
		}
		var digest *string
		if v.Digest != nil {
			value, ok := v.Digest.(string)
			if !ok {
				return nil, errProviderPayload
			}
			digest = &value
		}
		r := discovery.Release{Name: chart, Tag: tag, Version: app, ChartVersion: &tag, AppVersion: &app, Commit: digest, URL: repo, SourceCreated: sourceDate(created), Prerelease: strings.Contains(app, "-") || strings.Contains(app, "alpha") || strings.Contains(app, "beta") || strings.Contains(app, "rc")}
		if include(r) {
			rows = append(rows, r)
		}
	}
	slices.SortStableFunc(rows, func(a, b discovery.Release) int {
		av, aok := version.Parse(a.Tag)
		bv, bok := version.Parse(b.Tag)
		switch {
		case aok && bok:
			return bv.Compare(av)
		case aok:
			return -1
		case bok:
			return 1
		default:
			return 0
		}
	})
	return rows[:min(limit, len(rows))], nil
}

// DownloadHelmChart resolves the target chart version from index.yaml, downloads the .tgz archive,
// and verifies its SHA-256 digest before returning the bytes.
func DownloadHelmChart(ctx context.Context, s discovery.Source, chartVersion, expectedDigest string, wire http.RoundTripper) ([]byte, error) {
	if s.Kind != "helm" || strings.TrimSpace(s.Repo) == "" || strings.TrimSpace(s.Chart) == "" || strings.TrimSpace(chartVersion) == "" {
		return nil, errors.New("invalid_helm_source")
	}
	base := strings.TrimRight(strings.TrimSpace(s.Repo), "/")
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	get, err := providerReader(ctx, s, base, "", timeout, wire)
	if err != nil {
		return nil, err
	}
	rawIndex, err := get(base + "/index.yaml")
	if err != nil {
		return nil, err
	}
	var index struct{ Entries map[string]yaml.Node }
	if yaml.Unmarshal(rawIndex, &index) != nil {
		return nil, errProviderPayload
	}
	node, ok := index.Entries[s.Chart]
	if !ok {
		return nil, errors.New("helm_chart_not_found")
	}
	var list []struct {
		Version string   `yaml:"version"`
		Digest  string   `yaml:"digest"`
		URLs    []string `yaml:"urls"`
	}
	if node.Decode(&list) != nil {
		return nil, errProviderPayload
	}
	baseURL, err := url.Parse(base + "/")
	if err != nil {
		return nil, errProviderURL
	}
	wantDigest := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(expectedDigest)), "sha256:")
	for _, item := range list {
		if strings.TrimSpace(item.Version) != strings.TrimSpace(chartVersion) {
			continue
		}
		idxDigest := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(item.Digest)), "sha256:")
		if wantDigest != "" && idxDigest != "" && idxDigest != wantDigest {
			return nil, errors.New("helm_chart_digest_mismatch")
		}
		if len(item.URLs) == 0 {
			return nil, errors.New("helm_chart_url_missing")
		}
		rel, err := url.Parse(strings.TrimSpace(item.URLs[0]))
		if err != nil {
			return nil, errProviderURL
		}
		resolved := baseURL.ResolveReference(rel)
		data, err := get(resolved.String())
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		actual := hex.EncodeToString(sum[:])
		if wantDigest != "" && actual != wantDigest {
			return nil, errors.New("helm_chart_archive_digest_mismatch")
		}
		if idxDigest != "" && actual != idxDigest {
			return nil, errors.New("helm_chart_index_digest_mismatch")
		}
		return data, nil
	}
	return nil, errors.New("helm_chart_version_not_found")
}
