package taskmgmt

import "context"

type SnapshotReader interface {
	SnapshotPage(context.Context, string, int64, int, int) (map[string]any, error)
	SnapshotDetail(context.Context, string, int64, int64) (map[string]any, error)
}
