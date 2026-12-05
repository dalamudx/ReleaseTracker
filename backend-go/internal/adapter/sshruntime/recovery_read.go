package sshruntime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"os"
	"path"
	"reflect"
	"strings"
)

func ReviewOwnedRecovery(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any, want runtimeconn.SSHProjectOwner, payload map[string]any, action string) (runtimeconn.SSHRecoveryReview, error) {
	return ownedRecovery(ctx, target, jump, ref, want, payload, action, nil)
}
func ApplyOwnedRecovery(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any, want runtimeconn.SSHProjectOwner, payload map[string]any, action string, checkpoint func(context.Context) error) error {
	if checkpoint == nil {
		return errRecoveryFiles
	}
	_, e := ownedRecovery(ctx, target, jump, ref, want, payload, action, checkpoint)
	return e
}
func ownedRecovery(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any, want runtimeconn.SSHProjectOwner, payload map[string]any, action string, checkpoint func(context.Context) error) (runtimeconn.SSHRecoveryReview, error) {
	var result runtimeconn.SSHRecoveryReview
	var p ComposeProject
	raw, e := json.Marshal(ref)
	if e != nil || json.Unmarshal(raw, &p) != nil || !reflect.DeepEqual(p.model(), payload["target"]) {
		return result, errRecoveryFiles
	}
	wire, e := json.Marshal(payload)
	if e != nil {
		return result, errRecoveryFiles
	}
	var saved recoveryFiles
	if json.Unmarshal(wire, &saved) != nil {
		return result, errRecoveryFiles
	}
	_, e = inspectProject(ctx, target, jump, ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		d, e := inspectRecoveryFiles(fs, p, owner, want, saved, action)
		if e != nil {
			return e
		}
		dir, e := fs.RealPath(p.Dir)
		if e != nil || dir != owner.Directory {
			return errProject
		}
		engine := "docker"
		if strings.HasPrefix(p.Tool, "podman") {
			engine = "podman"
		}
		verified := false
		if d.checkRuntime {
			names, _ := payload["previous_images"].(map[string]any)
			if e := checkRecoveryNative(c, fs, p, owner, want, engine, names); e != nil {
				return e
			}
			if _, e := inspectRecoveryFiles(fs, p, owner, want, saved, action); e != nil {
				return e
			}
			verified = true
		}
		key, e := c.RuntimeIdentity(ctx, engine)
		if e != nil || key != want.RuntimeKey {
			return errIdentity
		}
		result = runtimeconn.SSHRecoveryReview{FileChange: d.change != nil, RunningMatchesConfiguration: verified}
		if checkpoint == nil {
			return nil
		}
		if action == "restore_files" && d.change != nil {
			return restoreOwnedFile(ctx, fs, p, owner, saved, checkpoint)
		}
		if e := checkpoint(ctx); e != nil {
			return e
		}
		after, e := inspectRecoveryFiles(fs, p, owner, want, saved, action)
		if e != nil {
			return e
		}
		if after.change != nil {
			return errRecoveryFiles
		}
		if verified {
			// The checkpoint can take time; verify the running replicas again before releasing their lock.
			names, _ := payload["previous_images"].(map[string]any)
			if e := checkRecoveryNative(c, fs, p, owner, want, engine, names); e != nil {
				return e
			}
			if _, e := inspectRecoveryFiles(fs, p, owner, want, saved, action); e != nil {
				return e
			}
			if _, e = fs.Lstat(saved.LockPath); errors.Is(e, os.ErrNotExist) {
				return nil
			}
			if e != nil {
				return errRecoveryFiles
			}
			entries, e := fs.ReadDir(saved.LockPath)
			if e != nil || len(entries) != 1 || entries[0].Name() != "owner" {
				return errRecoveryFiles
			}
			if e = fs.Remove(path.Join(saved.LockPath, "owner")); e != nil {
				return errRecoveryFiles
			}
			if e = fs.RemoveDirectory(saved.LockPath); e != nil {
				return errRecoveryFiles
			}
		}
		return nil
	})
	if e != nil {
		return runtimeconn.SSHRecoveryReview{}, e
	}
	return result, nil
}

// inspectRecoveryFiles never opens a path taken from the snapshot. Only the pinned owner, configured files and derived lock directory determine remote reads.
func inspectRecoveryFiles(fs *sftp.Client, p ComposeProject, owner, want runtimeconn.SSHProjectOwner, saved recoveryFiles, action string) (fileDecision, error) {
	var zero fileDecision
	lock := projectLockPath(owner.Directory, p.Project)
	if owner != want || saved.LockPath != lock || !lockToken.MatchString(saved.Token) {
		return zero, errRecoveryFiles
	}
	st, e := fs.Lstat(lock)
	present := e == nil
	if !present && !errors.Is(e, os.ErrNotExist) {
		return zero, errRecoveryFiles
	}
	var token *string
	if present {
		if !st.IsDir() {
			return zero, errRecoveryFiles
		}
		real, e := fs.RealPath(lock)
		if e != nil || real != lock {
			return zero, errRecoveryFiles
		}
		token, e = readInput(fs, path.Join(lock, "owner"), false)
		if e != nil || token == nil || *token != saved.Token {
			return zero, errRecoveryFiles
		}
	} else if action != "verify_and_unlock" {
		return zero, errRecoveryFiles
	}
	live, e := readProjectInputs(p, owner, want, fs)
	if e != nil {
		return zero, e
	}
	return p.reviewRecoveryFiles(owner.Directory, action, saved, live, token, present)
}
