package executormgmt

import (
	"context"
	"errors"
)

var ErrNotFound = errors.New("executor_not_found")

type Reader interface {
	ExecutorHistory(context.Context, int64, int, int, string, string) (map[string]any, error)
}
