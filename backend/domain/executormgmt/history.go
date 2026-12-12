package executormgmt

import (
	"context"
	"errors"
)

var ErrNotFound = errors.New("executor_not_found")

type Reader interface {
	Executors(context.Context, int, int, string) (map[string]any, error)
	Executor(context.Context, int64) (map[string]any, error)
	ExecutorHistory(context.Context, int64, int, int, string, string) (map[string]any, error)
}
