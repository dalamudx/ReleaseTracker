package sshruntime

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
	"github.com/pkg/sftp"
)

type historyOperation struct {
	material   runtimeconn.Material
	ref, base  recovery.Object
	owner      runtimeconn.SSHProjectOwner
	state      historyState
	comparison recovery.Comparison
	plan       LiteralImagePlan
	token      string
	names, up  []string
	targets    map[string]string
	ids        map[string]string
	submitted  bool
	guard      func(context.Context) error
}

func (op *historyOperation) Comparison() recovery.Comparison { return op.comparison }
func (op *historyOperation) Baseline() recovery.Object       { return op.base }
func (op *historyOperation) Close() error                    { return nil }

func ReadHistoryRecovery(ctx context.Context, m runtimeconn.Material, ref, snap recovery.Object) (recovery.Comparison, error) {
	op, e := PrepareHistoryRecovery(ctx, m, ref, snap)
	if e != nil {
		return recovery.Comparison{}, e
	}
	return op.Comparison(), nil
}

func PrepareHistoryRecovery(ctx context.Context, m runtimeconn.Material, ref, snap recovery.Object) (recovery.Prepared, error) {
	previous, _ := snap["previous_images"].(recovery.Object)
	baseline, _ := snap["native_baseline"].(recovery.Object)
	ids, e := historyImageIDs(previous, baseline)
	id, ok := number(snap["connection_id"])
	if e != nil || !ok || id != m.ID || !reflect.DeepEqual(m.SSHSnapshotIdentity(), snap["connection_identity"]) || !MatchesHistoryTarget(ref, snap) {
		return nil, errRecoveryFiles
	}
	op := &historyOperation{material: m, ref: ref, ids: ids, names: slices.Sorted(maps.Keys(ids)), token: newLockToken()}
	_, e = inspectProject(ctx, m, m.SSHJump, ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		if owner.RuntimeKey != snap["runtime_key"] || owner.LockPath() != snap["lock_path"] || requireUnlocked(fs, owner) != nil {
			return errProjectLock
		}
		op.owner = owner
		s, e := readHistoryState(ctx, p, owner, op.names, fs, c)
		if e != nil {
			return e
		}
		op.state = s
		read := projectReader(c, owner)
		current := map[string]string{}
		op.targets = map[string]string{}
		for _, name := range op.names {
			current[name] = s.images[name].(string)
			op.targets[name], e = historyAlias(p.engine(), previous[name].(string), ids[name], read)
			if e != nil {
				return e
			}
		}
		plan, summary, e := p.SourcePreview(s.inputs.files, s.rendered, op.targets, s.process)
		if e != nil {
			return e
		}
		op.plan = plan
		op.up, e = p.historyRecreateArgs(s, op.names, read)
		if e != nil {
			return e
		}
		base, e := p.deploymentSnapshot(m, owner, op.token, s.inputs, plan, summary, current, nil)
		if e != nil {
			return e
		}
		base["previous_images"], base["native_baseline"], base["runtime_key"] = s.images, s.baseline, owner.RuntimeKey
		op.base = base
		// The random lock token must not invalidate the next read of an unchanged plan.
		raw, e := json.Marshal([]any{s.rendered, s.baseline, op.up})
		if e != nil {
			return errImagePlan
		}
		op.comparison = recovery.NewSSHComparison(recovery.Object{"plan_id": summary["plan_id"], "state": fileHash(string(raw))}, current, op.targets)
		return requireUnlocked(fs, owner)
	})
	if e != nil {
		return nil, e
	}
	return op, nil
}

func (p ComposeProject) historyRecreateArgs(s historyState, names []string, read func([]string) (string, error)) ([]string, error) {
	args, e := p.withObservedEnv(s.inputs).RecreateArgs(p.Strategy == "override", names)
	if e != nil {
		return nil, e
	}
	help, e := p.recreateHelp(read)
	if e != nil {
		return nil, e
	}
	if slices.Contains(strings.Fields(help), "--pull") {
		return slices.Insert(args, len(args)-len(names), "--pull", "never"), nil
	}
	services, _ := s.rendered["services"].(recovery.Object)
	for _, name := range names {
		svc, _ := services[name].(recovery.Object)
		if policy := svc["pull_policy"]; policy != nil && policy != "missing" && policy != "never" {
			return nil, errProject
		}
	}
	return args, nil
}

func (op *historyOperation) checkTargets(p ComposeProject, c *Connection) error {
	read := projectReader(c, op.owner)
	for name, image := range op.targets {
		if !matchesImageID(p.engine(), image, op.ids[name], read) {
			return errIdentity
		}
	}
	return nil
}

// Recheck the staged file, native identity and lease before up, and again before unlocking.
func (op *historyOperation) checkInstalled(ctx context.Context, p ComposeProject, fs *sftp.Client, c *Connection) error {
	inputs := SourceInputs{maps.Clone(op.state.inputs.files)}
	inputs.files[op.plan.file] = &op.plan.staged
	_, rendered, process, e := readOwnedRender(p, op.owner, op.owner, fs, c)
	if _, unsafe := process["COMPOSE_REMOVE_ORPHANS"]; e != nil || unsafe || op.plan.ValidateRendered(rendered) != nil {
		return errImagePlan
	}
	if key, e := c.RuntimeIdentity(ctx, p.engine()); e != nil || key != op.owner.RuntimeKey || op.checkTargets(p, c) != nil {
		return errIdentity
	}
	if e := op.guard(ctx); e != nil {
		return e
	}
	return checkLockedInputs(fs, p, op.owner, op.token, inputs)
}

func (op *historyOperation) Submit(ctx context.Context, guard func(context.Context) error) error {
	if guard == nil || op.guard != nil {
		return recovery.ErrReview
	}
	op.guard = guard
	_, e := projectSession(ctx, op.material, op.material.SSHJump, op.ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		if owner != op.owner || guard(ctx) != nil {
			return recovery.ErrReview
		}
		// The encrypted safety point already contains this token. Retain it on any uncertain write.
		if e := c.writeOperation(ctx, func() error {
			_, e := acquireProjectLockWithToken(c, fs, owner, op.token)
			return e
		}); e != nil {
			return e
		}
		e := installReviewedFile(ctx, fs, c, p, owner, op.token, op.state.inputs, op.plan, func(ctx context.Context) error {
			return c.readOperation(ctx, func() error {
				fresh, e := readHistoryState(ctx, p, owner, op.names, fs, c)
				if e != nil || !reflect.DeepEqual(fresh, op.state) || op.checkTargets(p, c) != nil {
					return recovery.ErrReview
				}
				return guard(ctx)
			})
		})
		if e != nil {
			return e
		}
		if e = c.readOperation(ctx, func() error { return op.checkInstalled(ctx, p, fs, c) }); e != nil {
			return e
		}
		return c.writeCommand(ctx, owner.Directory, op.up)
	})
	op.submitted = e == nil
	return e
}

func (op *historyOperation) Verify(ctx context.Context, _ recovery.Object) (bool, error) {
	if !op.submitted {
		return false, recovery.ErrReview
	}
	ready := false
	_, e := projectSession(ctx, op.material, op.material.SSHJump, op.ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		if owner != op.owner {
			return errIdentity
		}
		e := c.readOperation(ctx, func() error {
			counts := op.state.baseline["counts"].(recovery.Object)
			for _, name := range op.names {
				ok, e := verifyNativeReplicas(p.engine(), p.Project, name, op.ids[name], counts[name].(int), false, projectReader(c, owner))
				if e != nil || !ok {
					return e
				}
			}
			ready = true
			return op.checkInstalled(ctx, p, fs, c)
		})
		if e != nil || !ready {
			return e
		}
		return c.writeOperation(ctx, func() error { return releaseProjectLock(fs, owner.LockPath(), op.token) })
	})
	return ready && e == nil, e
}
