package sshruntime

import (
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
)

var errProject = errors.New("invalid_ssh_compose_project")
var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,127}$`)
var serviceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

type ComposeProject struct {
	Project   string   `json:"project"`
	Dir       string   `json:"working_dir"`
	Config    []string `json:"config_files"`
	Env       []string `json:"env_files"`
	Profiles  []string `json:"profiles"`
	Tool      string   `json:"tool"`
	Strategy  string   `json:"write_strategy"`
	Discovery string   `json:"discovery_id"`
}

var discoveryID = regexp.MustCompile(`^[0-9a-f]{20}$`)

// ProjectArgs constructs argv for the bound tool; it neither opens SSH nor authorizes file access. Remote realpath/ownership still must be verified before mutation.
func (p ComposeProject) ProjectArgs(overrideExists bool) ([]string, error) {
	var args []string
	switch p.Tool {
	case "docker_compose":
		args = []string{"docker", "compose"}
	case "podman_compose":
		args = []string{"podman", "compose"}
	case "docker-compose", "podman-compose":
		args = []string{p.Tool}
	default:
		return nil, errProject
	}
	ctrl := func(s string) bool { return strings.IndexFunc(s, func(r rune) bool { return r < 32 }) >= 0 }
	if !projectName.MatchString(p.Project) || !path.IsAbs(p.Dir) || ctrl(p.Dir) || p.Strategy != "source" && p.Strategy != "override" || p.Discovery != "" && !discoveryID.MatchString(p.Discovery) || len(p.Config) < 1 || len(p.Config) > 8 || len(p.Env) > 8 || len(p.Profiles) > 16 {
		return nil, errProject
	}
	args = append(args, "--project-name", p.Project)
	dir := path.Clean(p.Dir)
	override := path.Join(dir, ".releasetracker-"+p.Project+".override.yml")
	seen := map[string]bool{override: true}
	for i, files := range [][]string{p.Config, p.Env} {
		flag := "-f"
		if i == 1 {
			flag = "--env-file"
		}
		for _, file := range files {
			if file == "" || strings.HasPrefix(file, "-") || ctrl(file) {
				return nil, errProject
			}
			absolute := path.Clean(file)
			if !path.IsAbs(file) {
				absolute = path.Join(dir, file)
			}
			if dir != "/" && absolute != dir && !strings.HasPrefix(absolute, dir+"/") || seen[absolute] {
				return nil, errProject
			}
			seen[absolute] = true
			args = append(args, flag, absolute)
		}
		if i == 0 && p.Strategy == "override" && overrideExists {
			args = append(args, "-f", override)
		}
	}
	for _, profile := range p.Profiles {
		if !serviceName.MatchString(profile) {
			return nil, errProject
		}
		args = append(args, "--profile", profile)
	}
	return args, nil
}

// A staged primary Compose file is inside the private lock directory. Keep relative binds and build contexts rooted at the original primary file, not at the lock.
func (p ComposeProject) stagedArgs(inputs SourceInputs, plan LiteralImagePlan, tmp string, lock string) ([]string, error) {
	if _, ok := inputs.files[plan.file]; !ok || path.Dir(tmp) != lock || !strings.HasPrefix(path.Base(tmp), ".stage-") || !lockToken.MatchString(strings.TrimPrefix(path.Base(tmp), ".stage-")) {
		return nil, errProject
	}
	args, e := p.withObservedEnv(inputs).ProjectArgs(p.Strategy == "override" && (inputs.files[p.overridePath()] != nil || plan.file == p.overridePath()))
	if e != nil {
		return nil, e
	}
	for i := 1; i < len(args); i++ {
		if args[i] == plan.file && (args[i-1] == "-f" || args[i-1] == "--env-file") {
			args[i] = tmp
			if first := projectPaths(p.Dir, p.Config)[0]; first == plan.file {
				args = append(args, "--project-directory", path.Dir(first))
			}
			return args, nil
		}
	}
	return nil, errProject
}

// RecreateArgs rejects an empty scope: Compose interprets `up` without service arguments as the entire project.
func (p ComposeProject) RecreateArgs(overrideExists bool, services []string) ([]string, error) {
	if len(services) == 0 {
		return nil, errProject
	}
	names := slices.Clone(services)
	slices.Sort(names)
	for i, name := range names {
		if !serviceName.MatchString(name) || i > 0 && names[i-1] == name {
			return nil, errProject
		}
	}
	args, e := p.ProjectArgs(overrideExists)
	if e != nil {
		return nil, e
	}
	return append(append(args, "up", "-d", "--no-deps", "--no-build", "--force-recreate"), names...), nil
}
