package sshruntime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const composeLabel = "com.docker.compose."

var discoveryCID = regexp.MustCompile(`^[a-f0-9]{12,64}$`)

type ProjectDiscovery = runtimeconn.ProjectDiscovery

func DiscoverProjects(ctx context.Context, m runtimeconn.Material, jump *runtimeconn.Material) (ProjectDiscovery, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	c, e := Connect(ctx, m, jump)
	if e != nil {
		return ProjectDiscovery{}, e
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	r := discoverProjects(c.probeCommand)
	if ctx.Err() != nil {
		return ProjectDiscovery{}, ctx.Err()
	}
	return r, nil
}
func discoverProjects(read probeCommand) ProjectDiscovery {
	tools := probeTools(read)
	r := ProjectDiscovery{Items: []ProjectItem{}, Tools: tools, Warnings: []string{}, ReadOnly: true, EngineKeys: map[string]string{}}
	remaining := 200
	for _, engine := range []string{"docker", "podman"} {
		choices := toolChoices(tools, engine)
		if len(choices) == 0 {
			continue
		}
		key, e := runtimeIdentity(engine, func(cmd string) (string, error) {
			v, e := read(cmd)
			if e != nil || !v.ok {
				return "", errIdentity
			}
			return v.out, nil
		})
		if e == nil {
			r.EngineKeys[engine] = key
		} else {
			r.Warnings = append(r.Warnings, engine+": runtime_identity_unavailable")
		}
		ids := []string{}
		seen := map[string]bool{}
		groups := map[string][]map[string]string{}
		truncated := false
		scan := func() string {
			for _, label := range []string{composeLabel + "project", "io.podman.compose.project"} {
				v, e := read(engine + " ps --all --no-trunc --filter label=" + label + " --format '{{.ID}}'")
				if e != nil || !v.ok {
					return "container_list_failed"
				}
				for _, line := range lines(v.out) {
					id := strings.TrimSpace(line)
					if !discoveryCID.MatchString(id) {
						return "invalid_container_id"
					}
					if !seen[id] && len(ids) <= 200 {
						seen[id] = true
						ids = append(ids, id)
					}
				}
			}
			if len(ids) > remaining {
				ids = ids[:remaining]
				truncated = true
				r.Truncated = true
			}
			remaining -= len(ids)
			for batch := range slices.Chunk(ids, 20) {
				v, e := read(engine + " inspect --format '{{json .Config.Labels}}' " + strings.Join(batch, " "))
				if e != nil || !v.ok {
					return "container_labels_unavailable"
				}
				ll := lines(v.out)
				if len(ll) != len(batch) {
					return "incomplete_container_labels"
				}
				for _, line := range ll {
					var obj map[string]any
					if json.Unmarshal([]byte(line), &obj) != nil {
						return "invalid_container_labels"
					}
					row := map[string]string{}
					for _, k := range []string{composeLabel + "project", composeLabel + "service", composeLabel + "oneoff", composeLabel + "project.working_dir", composeLabel + "project.config_files", composeLabel + "project.environment_file", "io.podman.compose.project"} {
						if raw, ok := obj[k]; ok {
							s, ok := raw.(string)
							if !ok || utf8.RuneCountInString(s) > 4096 || hasControl(s) {
								return "invalid_container_labels"
							}
							row[k] = s
						}
					}
					name, other := row[composeLabel+"project"], row["io.podman.compose.project"]
					if name != "" && other != "" && other != name {
						return "conflicting_project_labels"
					}
					if name == "" {
						name = other
					}
					if !projectName.MatchString(name) || strings.EqualFold(row[composeLabel+"oneoff"], "true") {
						continue
					}
					groups[name] = append(groups[name], row)
				}
			}
			return ""
		}
		if warning := scan(); warning != "" {
			r.Warnings = append(r.Warnings, engine+": "+warning)
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(groups)) {
			item := candidate(engine, name, groups[name], choices, truncated)
			item.Verified = key != ""
			r.Items = append(r.Items, item)
		}
	}
	return r
}
func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

var errDiscovery = errors.New("discovered Compose configuration changed; refresh discovery")
