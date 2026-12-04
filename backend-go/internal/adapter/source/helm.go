package source

import (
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
