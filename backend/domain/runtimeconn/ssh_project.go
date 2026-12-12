package runtimeconn

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
)

// SSHProjectOwner is read from a pinned SSH target: the engine key, Compose project and canonical remote directory. It is evidence, never a write permit.
type SSHProjectOwner struct{ RuntimeKey, Project, Directory string }

func (m Material) SSHSnapshotIdentity() map[string]any {
	v := map[string]any{}
	for _, k := range []string{"host", "port", "username", "host_key", "proxy_connection_id"} {
		v[k] = m.Config[k]
	}
	return v
}
func (o SSHProjectOwner) LockPath() string {
	sum := sha256.Sum256([]byte(o.Directory + "\x00" + o.Project))
	return path.Join(o.Directory, ".releasetracker-"+hex.EncodeToString(sum[:10])+".lock")
}

type SSHProjectRead func(context.Context, Material, *Material, map[string]any) (SSHProjectOwner, error)
type SSHNativeRead func(context.Context, Material, *Material, map[string]any, SSHProjectOwner, []string) (map[string]any, error)

// SSHRecoveryReview is a preflight result, not evidence that a file or container was restored.
type SSHRecoveryReview struct{ FileChange, RunningMatchesConfiguration bool }
type SSHRecoveryRead func(context.Context, Material, *Material, map[string]any, SSHProjectOwner, map[string]any, string) (SSHRecoveryReview, error)
type SSHRecoveryApply func(context.Context, Material, *Material, map[string]any, SSHProjectOwner, map[string]any, string, func(context.Context) error) error
type SSHSourceEvidence struct{ State, Current, Desired string }
type SSHSourceReview struct {
	Summary  map[string]any
	Evidence SSHSourceEvidence
}
