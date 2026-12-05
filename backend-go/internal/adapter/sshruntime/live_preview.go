package sshruntime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"gopkg.in/yaml.v3"
	"io"
	"reflect"
	"strings"
)

// PublicSourceReview deliberately omits staged files, process environment, and the raw Compose render.
type PublicSourceReview = runtimeconn.SSHSourceReview

func readComposeRender(c *Connection, cwd string, args []string) (map[string]any, error) {
	args = append(args, "config")
	for i, a := range args {
		args[i] = quoteArg(a)
	}
	out, e := c.readCommand(cwd + strings.Join(args, " "))
	if e != nil {
		return nil, e
	}
	var obj map[string]any
	dec := yaml.NewDecoder(strings.NewReader(out))
	if e = dec.Decode(&obj); e != nil || obj == nil || !errors.Is(dec.Decode(new(any)), io.EOF) {
		return nil, errImagePlan
	}
	raw, e := json.Marshal(obj)
	if e != nil {
		return nil, errImagePlan
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	var rendered map[string]any
	if e = d.Decode(&rendered); e != nil {
		return nil, errImagePlan
	}
	return rendered, nil
}
func quoteArg(v string) string { return "'" + strings.ReplaceAll(v, "'", `'"'"'`) + "'" }
func PreviewOwnedSource(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any, want runtimeconn.SSHProjectOwner, key []byte, bindings deployplan.BoundServices) (PublicSourceReview, error) {
	var review PublicSourceReview
	_, e := inspectProject(ctx, target, jump, ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		if len(key) == 0 || p.Strategy == "source" && len(p.Config) != 1 {
			return errProject
		}
		if p.Discovery != "" {
			observed := discoverProjects(c.probeCommand)
			if err := p.verifyDiscovery(observed); err != nil {
				return err
			}
			engine := "docker"
			if strings.HasPrefix(p.Tool, "podman") {
				engine = "podman"
			}
			if observed.EngineKeys[engine] != want.RuntimeKey {
				return errIdentity
			}
		}
		before, e := readProjectInputs(p, owner, want, fs)
		if e != nil {
			return e
		}
		args, e := p.ProjectArgs(before.files[p.overridePath()] != nil)
		if e != nil {
			return e
		}
		for _, src := range projectPaths(p.Dir, p.Config) {
			raw := before.files[src]
			if raw == nil {
				return errProject
			}
			if _, e := sourceServices(*raw); e != nil {
				return e
			}
		}
		if override := before.files[p.overridePath()]; override != nil {
			if _, e := ownedOverride(*override); e != nil {
				return e
			}
		}
		cwd := "cd " + quoteArg(owner.Directory) + " && "
		env, e := c.readCommand(cwd + "env -0")
		if e != nil {
			return e
		}
		process := map[string]string{}
		for _, entry := range strings.Split(env, "\x00") {
			k, _, ok := strings.Cut(entry, "=")
			if ok {
				process[k] = ""
			}
		}
		for _, k := range []string{"COMPOSE_ENV_FILES", "COMPOSE_DISABLE_ENV_FILE"} {
			if _, ok := process[k]; ok {
				return errImagePlan
			}
		}
		rendered, e := readComposeRender(c, cwd, args)
		if e != nil {
			return e
		}
		after, e := readProjectInputs(p, owner, want, fs)
		if e != nil {
			return e
		}
		dir, e := fs.RealPath(p.Dir)
		if e != nil || dir != owner.Directory || !reflect.DeepEqual(before.files, after.files) {
			return errProject
		}
		sv, _ := rendered["services"].(map[string]any)
		current := map[string]string{}
		for name := range bindings {
			row, _ := sv[name].(map[string]any)
			current[name], _ = row["image"].(string)
		}
		targets, e := bindings.Resolve(current)
		if e != nil {
			return e
		}
		engine := "docker"
		if strings.HasPrefix(p.Tool, "podman") {
			engine = "podman"
		}
		k, e := c.RuntimeIdentity(ctx, engine)
		if e != nil || k != owner.RuntimeKey {
			return errIdentity
		}
		_, review.Summary, review.Evidence, e = p.ReviewSource(key, before, rendered, targets, process)
		return e
	})
	if e != nil {
		return PublicSourceReview{}, e
	}
	return review, nil
}
