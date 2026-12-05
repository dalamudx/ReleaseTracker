package runtimeconn

import (
	"context"
)

// SSHProjectOwner is read from a pinned SSH target: the engine key, Compose project and canonical remote directory. It is evidence, never a write permit.
type SSHProjectOwner struct{ RuntimeKey, Project, Directory string }
type SSHProjectRead func(context.Context, Material, *Material, map[string]any) (SSHProjectOwner, error)

// SSHRecoveryReview is a preflight result, not evidence that a file or container was restored.
type SSHRecoveryReview struct{ FileChange, RunningMatchesConfiguration bool }
type SSHRecoveryRead func(context.Context, Material, *Material, map[string]any, SSHProjectOwner, map[string]any, string) (SSHRecoveryReview, error)
type SSHRecoveryApply func(context.Context, Material, *Material, map[string]any, SSHProjectOwner, map[string]any, string, func(context.Context) error) error
type SSHSourceEvidence struct{ State, Current, Desired string }
type SSHSourceReview struct {
	Summary  map[string]any
	Evidence SSHSourceEvidence
}
