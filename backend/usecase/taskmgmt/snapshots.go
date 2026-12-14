package taskmgmt

import (
	"context"
	"errors"
)

var ErrSnapshotCapture = errors.New("Cannot capture a stable snapshot. Check runtime access, target bindings and active operations.")

type SnapshotReader interface {
	SnapshotPage(context.Context, string, int64, int, int) (map[string]any, error)
	SnapshotDetail(context.Context, string, int64, int64) (map[string]any, error)
}
