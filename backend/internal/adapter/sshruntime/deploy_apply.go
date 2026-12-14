package sshruntime

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
	"github.com/pkg/sftp"
	"maps"
	"reflect"
	"slices"
	"strings"
)

var errSSHNoChange = errors.New("ssh_no_project_mutation_needed")

func (p ComposeProject) engine() string {
	if strings.HasPrefix(p.Tool, "podman") {
		return "podman"
	}
	return "docker"
}

func projectReader(c *Connection, owner runtimeconn.SSHProjectOwner) func([]string) (string, error) {
	return func(args []string) (string, error) {
		for i, a := range args {
			args[i] = quoteArg(a)
		}
		return c.readCommand("cd " + quoteArg(owner.Directory) + " && " + strings.Join(args, " "))
	}
}

func (p ComposeProject) recreateHelp(read func([]string) (string, error)) (string, error) {
	tool := []string{p.Tool}
	if strings.HasSuffix(p.Tool, "_compose") {
		tool = []string{p.engine(), "compose"}
	}
	help, e := read(append(tool, "up", "--help"))
	if e != nil {
		return "", e
	}
	for _, flag := range []string{"--no-deps", "--no-build", "--force-recreate"} {
		if !strings.Contains(help, flag) {
			return "", errProject
		}
	}
	return help, nil
}

// ApplyOwnedDeployment submits only bound services. An acknowledged up is not readiness success.
func ApplyOwnedDeployment(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any, want runtimeconn.SSHProjectOwner, key []byte, bindings deployplan.BoundServices, markers map[string]string, checkpoint func(context.Context, deployplan.SSHDeploymentPoint) error) (deployplan.SSHDeploymentResult, error) {
	var result deployplan.SSHDeploymentResult
	if checkpoint == nil {
		return result, errProject
	}
	_, err := projectSession(ctx, target, jump, ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) (err error) {
		if owner != want {
			return errProject
		}
		token := ""
		if err = c.writeOperation(ctx, func() error { var e error; token, e = acquireProjectLock(c, fs, owner); return e }); err != nil {
			return err
		}
		uncertain := false
		defer func() {
			if !uncertain {
				err = errors.Join(err, c.writeOperation(ctx, func() error { return releaseProjectLock(fs, owner.LockPath(), token) }))
			}
		}()
		s := preparedSource{project: p, owner: owner}
		if err = c.readOperation(ctx, func() error { return s.read(ctx, target, ref, want, key, bindings, nil, fs, c) }); err != nil {
			return err
		}
		names := slices.Sorted(maps.Keys(s.targets))
		if len(names) == 0 {
			return errProject
		}
		engine, read := p.engine(), projectReader(c, owner)
		if err = c.readOperation(ctx, func() error {
			_, e := p.recreateHelp(read)
			return e
		}); err != nil {
			return err
		}
		plan, summary, err := s.markDeployment(markers)
		if err != nil {
			return err
		}
		result.Plan = summary
		expected, counts := map[string]any{}, map[string]any{}
		err = installReviewedFile(ctx, fs, c, p, owner, token, s.inputs, plan, func(ctx context.Context) error {
			pulled := map[string]bool{}
			for _, name := range names {
				image := s.targets[name]
				if pulled[image] {
					continue
				}
				if e := c.writeCommand(ctx, owner.Directory, []string{engine, "pull", image}); e != nil {
					return e
				}
				pulled[image] = true
			}
			point := deployplan.SSHDeploymentPoint{Owner: owner}
			e := c.readOperation(ctx, func() error {
				fresh := preparedSource{project: p, owner: owner}
				if e := fresh.read(ctx, target, ref, want, key, bindings, &point.Evidence, fs, c); e != nil {
					return e
				}
				if !reflect.DeepEqual(s.inputs.files, fresh.inputs.files) || !reflect.DeepEqual(s.review, fresh.review) {
					return errImagePlan
				}
				var e error
				point.Baseline, e = captureNativeBaseline(engine, p.Project, fresh.rendered, names, read)
				if e != nil {
					return e
				}
				services, _ := fresh.rendered["services"].(map[string]any)
				old := s.inputs.files[s.plan.file]
				point.NoChange = old != nil && *old == s.plan.staged
				for _, name := range names {
					id, e := read([]string{engine, "image", "inspect", "--format", "{{.Id}}", s.targets[name]})
					if e != nil {
						return e
					}
					id = strings.TrimSpace(id)
					if !nativeID.MatchString(strings.TrimPrefix(id, "sha256:")) {
						return errIdentity
					}
					expected[name] = id
					row, _ := services[name].(map[string]any)
					n, e := replicaCount(row)
					if e != nil {
						return e
					}
					counts[name] = n
					if point.NoChange {
						ok, e := verifyNativeReplicas(engine, p.Project, name, id, n, false, read)
						if e != nil {
							return e
						}
						point.NoChange = ok
					}
				}
				if !point.NoChange {
					point.Snapshot, e = p.deploymentSnapshot(target, owner, token, s.inputs, plan, summary, s.current, markers)
					if e == nil {
						point.Snapshot["native_baseline"] = point.Baseline
						point.Snapshot["runtime_key"] = owner.RuntimeKey
					}
				}
				return e
			})
			if e != nil {
				return e
			}
			if e = checkpoint(ctx, point); e != nil {
				return e
			}
			if point.NoChange {
				result.Skipped = true
				return errSSHNoChange
			}
			uncertain = true
			return nil
		})
		if err == errSSHNoChange {
			return nil
		}
		if err != nil {
			return err
		}
		args, e := p.withObservedEnv(s.inputs).RecreateArgs(s.inputs.files[p.overridePath()] != nil || p.Strategy == "override", names)
		if e != nil {
			return e
		}
		if e = c.writeCommand(ctx, owner.Directory, args); e != nil {
			return e
		}
		result.ReadinessContext = map[string]any{"deferred": true, "expected": expected, "counts": counts, "targets": s.targets, "target": p.model()}
		uncertain = false
		return nil
	})
	if err != nil {
		return deployplan.SSHDeploymentResult{}, err
	}
	return result, nil
}
