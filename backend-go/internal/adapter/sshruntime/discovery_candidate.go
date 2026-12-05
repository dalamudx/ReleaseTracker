package sshruntime

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"maps"
	"path"
	"slices"
	"strings"
)

type ProjectItem = runtimeconn.ProjectItem

func hasControl(s string) bool { return strings.IndexFunc(s, func(r rune) bool { return r < 32 }) >= 0 }
func splitPaths(s string) []string {
	out := []string{}
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}
func validPaths(files []string) bool {
	seen := map[string]bool{}
	for _, f := range files {
		if seen[f] || strings.HasPrefix(f, "-") || hasControl(f) {
			return false
		}
		seen[f] = true
	}
	return len(files) <= 8
}
func projectPaths(dir string, files []string) []string {
	out := slices.Clone(files)
	for i, f := range out {
		if path.IsAbs(f) {
			out[i] = path.Clean(f)
		} else {
			out[i] = path.Join(dir, f)
		}
	}
	return out
}
func candidate(engine, name string, rows []map[string]string, choices []string, truncated bool) ProjectItem {
	v := ProjectItem{ID: fileHash(engine + "\x00" + name)[:20], Engine: engine, Project: name, Choices: choices, Strategy: "source", Profiles: []string{}, Warnings: []string{}}
	names := map[string]bool{}
	var meta [3]string
	conflict := false
	for i, row := range rows {
		dir := row[composeLabel+"project.working_dir"]
		c, e := row[composeLabel+"project.config_files"], row[composeLabel+"project.environment_file"]
		cf, ef := splitPaths(c), splitPaths(e)
		if path.IsAbs(dir) && len(cf) > 0 && validPaths(cf) && validPaths(ef) {
			dir = path.Clean(dir)
			c = strings.Join(projectPaths(dir, cf), ",")
			e = strings.Join(projectPaths(dir, ef), ",")
		}
		m := [3]string{dir, c, e}
		if i > 0 && m != meta {
			conflict = true
		}
		meta = m
		if s := row[composeLabel+"service"]; s != "" {
			names[s] = true
		}
	}
	if conflict {
		v.Warnings = append(v.Warnings, "conflicting_project_metadata")
		meta = [3]string{}
	}
	v.Dir = meta[0]
	v.Config = splitPaths(meta[1])
	v.Env = splitPaths(meta[2])
	if n := len(v.Config); v.Dir != "" && n > 0 && projectPaths(v.Dir, v.Config)[n-1] == path.Join(v.Dir, ".releasetracker-"+name+".override.yml") {
		v.Config = v.Config[:n-1]
		v.Strategy = "override"
	}
	if !path.IsAbs(v.Dir) || len(v.Config) == 0 || !validPaths(v.Config) || !validPaths(v.Env) {
		v.Warnings = append(v.Warnings, "incomplete_project_metadata")
	}
	if len(choices) != 1 {
		v.Warnings = append(v.Warnings, "choose_compose_tool")
	} else if !truncated {
		v.Tool = &choices[0]
	}
	if truncated {
		v.Warnings = append(v.Warnings, "incomplete_discovery")
	}
	slices.Sort(v.Warnings)
	v.Services = append([]string{}, slices.Sorted(maps.Keys(names))...)
	return v
}
func (p ComposeProject) verifyDiscovery(r ProjectDiscovery) error {
	for _, v := range r.Items {
		if v.ID != p.Discovery {
			continue
		}
		if v.Project != p.Project || path.Clean(p.Dir) != v.Dir || !slices.Equal(v.Config, projectPaths(p.Dir, p.Config)) || !slices.Equal(v.Env, projectPaths(p.Dir, p.Env)) || !slices.Equal(v.Profiles, p.Profiles) || !slices.Contains(v.Choices, p.Tool) {
			return errDiscovery
		}
		for _, w := range v.Warnings {
			if w != "choose_compose_tool" {
				return errDiscovery
			}
		}
		return nil
	}
	return errDiscovery
}
