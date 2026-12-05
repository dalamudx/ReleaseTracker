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
	"maps"
	"reflect"
	"slices"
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
	return reviewOwnedInputs(ctx, target, jump, ref, want, key, bindings, nil, nil)
}

// Admission collects private running-image evidence over the same pinned session as the file review. Do not expose it as the public preview response.
func ReadOwnedAdmission(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any, want runtimeconn.SSHProjectOwner, key []byte, bindings deployplan.BoundServices) (deployplan.Evidence, error) {
	var ev deployplan.Evidence
	_, e := reviewOwnedInputs(ctx, target, jump, ref, want, key, bindings, &ev, nil)
	if e != nil {
		return deployplan.Evidence{}, e
	}
	return ev, nil
}
func reviewOwnedInputs(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any, want runtimeconn.SSHProjectOwner, key []byte, bindings deployplan.BoundServices, admission *deployplan.Evidence, visit func(*Connection, *sftp.Client, preparedSource) error) (PublicSourceReview, error) {
	var review PublicSourceReview
	_, e := inspectProject(ctx, target, jump, ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		if len(key) == 0 {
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
		args, e := p.renderArgs(before)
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
		var plan LiteralImagePlan
		plan, review.Summary, review.Evidence, e = p.ReviewSource(key, before, rendered, targets, process)
		if e == nil && admission != nil {
			proofs, markers := []deployplan.Object{}, []deployplan.Object{}
			names := slices.Sorted(maps.Keys(bindings))
			byRank := map[int]deployplan.Object{}
			read := func(args []string) (string, error) {
				for i, v := range args {
					args[i] = quoteArg(v)
				}
				return c.readCommand(cwd + strings.Join(args, " "))
			}
			for _, name := range names {
				row, _ := sv[name].(map[string]any)
				marker := deployplan.Object{}
				switch vals := row["labels"].(type) {
				case map[string]any:
					for k, v := range vals {
						if s, ok := v.(string); ok {
							marker[k] = s
						}
					}
				case []any:
					for _, v := range vals {
						if s, ok := v.(string); ok {
							k, val, cut := strings.Cut(s, "=")
							if cut && k != "" {
								marker[k] = val
							}
						}
					}
				}
				markers = append(markers, marker)
				if len(bindings[name].Proofs) == 0 {
					continue
				}
				ids, records, e := runningSSHArtifacts(engine, p.Project, name, read)
				if e != nil {
					return e
				}
				for _, sub := range bindings[name].Proofs {
					v, e := deployplan.SSHArtifactProof(sub.Selected, sub.Channel, name, current[name], targets[name], ids, records)
					if e != nil {
						return e
					}
					byRank[sub.Rank] = v
				}
			}
			for _, i := range slices.Sorted(maps.Keys(byRank)) {
				proofs = append(proofs, byRank[i])
			}
			*admission, e = deployplan.SSHAdmissionEvidence(target, ref, p.model(), current, review.Evidence, markers, proofs)
		}
		if e == nil && visit != nil {
			e = visit(c, fs, preparedSource{project: p, owner: owner, inputs: before, plan: plan, rendered: rendered, current: current, targets: targets, review: review})
		}
		return e
	})
	if e != nil {
		return PublicSourceReview{}, e
	}
	return review, nil
}
