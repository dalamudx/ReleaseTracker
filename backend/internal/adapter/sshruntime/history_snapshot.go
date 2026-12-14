package sshruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
	"github.com/pkg/sftp"
)

func MatchesHistoryTarget(ref, snap recovery.Object) bool {
	var p ComposeProject
	b, e := json.Marshal(ref)
	if e != nil || ref["mode"] != "ssh_compose" || json.Unmarshal(b, &p) != nil || !reflect.DeepEqual(p.model(), snap["target"]) {
		return false
	}
	_, e = p.ProjectArgs(false)
	return e == nil
}

// Never infer a historical artifact from the current meaning of a mutable tag.
func historyImageIDs(images, baseline recovery.Object) (map[string]string, error) {
	groups, _ := baseline["containers"].(recovery.Object)
	counts, _ := baseline["counts"].(recovery.Object)
	configured, _ := baseline["images"].(recovery.Object)
	if baseline["kind"] != "ssh_compose" || len(images) == 0 || len(images) != len(groups) || !reflect.DeepEqual(configured, images) {
		return nil, errIdentity
	}
	ids := map[string]string{}
	for name, v := range images {
		image, _ := v.(string)
		rows, _ := groups[name].([]any)
		n, ok := number(counts[name])
		if !serviceName.MatchString(name) || !validImage(image) || !ok || n < 1 || n > 64 || int64(len(rows)) != n {
			return nil, errIdentity
		}
		for _, raw := range rows {
			row, _ := raw.(recovery.Object)
			id, _ := row["image_id"].(string)
			id = strings.TrimPrefix(id, "sha256:")
			if !nativeID.MatchString(id) || ids[name] != "" && ids[name] != id {
				return nil, errIdentity
			}
			ids[name] = id
		}
	}
	return ids, nil
}

func matchesImageID(engine, image, id string, read func([]string) (string, error)) bool {
	raw, e := read([]string{engine, "image", "inspect", "--format", "{{.Id}}", image})
	return e == nil && strings.TrimPrefix(strings.TrimSpace(raw), "sha256:") == id
}

func historyAlias(engine, image, id string, read func([]string) (string, error)) (string, error) {
	if matchesImageID(engine, image, id, read) {
		return image, nil
	}
	// A moved tag may still have its original local repository digest. Never retag a shared image.
	raw, e := read([]string{engine, "image", "inspect", "sha256:" + id})
	var records []deployplan.SSHImageRecord
	if e != nil || json.Unmarshal([]byte(raw), &records) != nil || len(records) != 1 || strings.TrimPrefix(records[0].ID, "sha256:") != id || strings.Contains(image, "@") {
		return "", errIdentity
	}
	slices.Sort(records[0].RepoDigests)
	for _, alias := range records[0].RepoDigests {
		_, digest, ok := strings.Cut(alias, "@sha256:")
		candidate := deployplan.SSHImageRecord{RepoDigests: []string{alias}}
		if ok && validImage(alias) && nativeID.MatchString(digest) && candidate.HasRepositoryDigest(image, digest) && matchesImageID(engine, alias, id, read) {
			return alias, nil
		}
	}
	return "", errIdentity
}

type historyState struct {
	inputs   SourceInputs
	rendered recovery.Object
	process  map[string]string
	baseline recovery.Object
	images   recovery.Object
}

func readHistoryState(ctx context.Context, p ComposeProject, owner runtimeconn.SSHProjectOwner, names []string, fs *sftp.Client, c *Connection) (s historyState, e error) {
	if p.Discovery != "" {
		observed := discoverProjects(c.probeCommand)
		if p.verifyDiscovery(observed) != nil || observed.EngineKeys[p.engine()] != owner.RuntimeKey {
			return s, errIdentity
		}
	}
	s.inputs, s.rendered, s.process, e = readOwnedRender(p, owner, owner, fs, c)
	if e != nil {
		return s, e
	}
	if _, set := s.process["COMPOSE_REMOVE_ORPHANS"]; set {
		return s, errProject
	}
	s.baseline, e = captureNativeBaseline(p.engine(), p.Project, s.rendered, names, projectReader(c, owner))
	if e != nil {
		return s, e
	}
	s.images = s.baseline["images"].(recovery.Object)
	if _, e = historyImageIDs(s.images, s.baseline); e != nil {
		return s, e
	}
	key, e := c.RuntimeIdentity(ctx, p.engine())
	if e != nil || key != owner.RuntimeKey {
		return s, errIdentity
	}
	return s, nil
}

func requireUnlocked(fs *sftp.Client, owner runtimeconn.SSHProjectOwner) error {
	if _, e := fs.Lstat(owner.LockPath()); !errors.Is(e, os.ErrNotExist) {
		return errProjectLock
	}
	return nil
}

// CaptureHistorySnapshot is read-only. File restoration under an existing project lock is a separate operation.
func CaptureHistorySnapshot(ctx context.Context, m runtimeconn.Material, jump *runtimeconn.Material, ref recovery.Object, want runtimeconn.SSHProjectOwner, names []string) (recovery.Object, error) {
	var snapshot recovery.Object
	_, e := inspectProject(ctx, m, jump, ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		if owner != want || requireUnlocked(fs, owner) != nil {
			return errProjectLock
		}
		s, e := readHistoryState(ctx, p, owner, names, fs, c)
		if e != nil {
			return e
		}
		after, e := readProjectInputs(p, owner, want, fs)
		if e != nil || !reflect.DeepEqual(s.inputs, after) || requireUnlocked(fs, owner) != nil {
			return errProjectLock
		}
		snapshot = recovery.Object{"target": p.model(), "connection_id": m.ID, "host_key": m.Config["host_key"], "connection_identity": m.SSHSnapshotIdentity(), "lock_path": owner.LockPath(), "runtime_key": owner.RuntimeKey, "previous_images": s.images, "native_baseline": s.baseline}
		return nil
	})
	if e != nil {
		return nil, e
	}
	return snapshot, nil
}
