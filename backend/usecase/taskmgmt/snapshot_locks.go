package taskmgmt

import (
	"context"
	"errors"
)

var ErrSnapshotMissing = errors.New("Snapshot not found")
var ErrSnapshotRecoveryRequired = errors.New("SSH Compose snapshots must be unlocked through verified project recovery")
var ErrSnapshotLocked = errors.New("Snapshot is locked and cannot be deleted")
var ErrSnapshotInUse = errors.New("Snapshot is currently in use by a rollback")

type SnapshotLocks interface {
	SetSnapshotLocked(context.Context, string, int64, int64, bool) error
}

type SnapshotDeleter interface {
	DeleteExecutorSnapshot(context.Context, string, int64, int64) error
}
