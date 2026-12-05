package taskmgmt

import (
	"context"
	"errors"
)

var ErrNotRetryable = errors.New("Only failed fetch tasks can be retried here")
var ErrNotCancellable = errors.New("Only queued or waiting tasks can be cancelled")

type Receipt struct {
	ID    int64  `json:"task_id"`
	State string `json:"status"`
}

type Commands interface {
	CancelTask(context.Context, string, int64) (bool, error)
	RetryFetchTask(context.Context, string, int64) (Receipt, error)
}
