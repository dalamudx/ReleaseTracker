package runtimeconn

import (
	"context"
)

// SSHProjectOwner is read from a pinned SSH target: the engine key, Compose project and canonical remote directory. It is evidence, never a write permit.
type SSHProjectOwner struct{ RuntimeKey, Project, Directory string }
type SSHProjectRead func(context.Context, Material, *Material, map[string]any) (SSHProjectOwner, error)
type SSHSourceEvidence struct{ State, Current, Desired string }
type SSHSourceReview struct {
	Summary  map[string]any
	Evidence SSHSourceEvidence
}
