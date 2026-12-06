package taskmgmt

import (
	"context"
	"errors"
)

var ErrSnapshotMissing = errors.New("Snapshot not found")
var ErrSnapshotRecoveryRequired = errors.New("SSH Compose snapshots must be unlocked through verified project recovery")

type SnapshotLocks interface {
	SetSnapshotLocked(context.Context, string, int64, int64, bool) error
}
