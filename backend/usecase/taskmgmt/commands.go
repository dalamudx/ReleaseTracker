package taskmgmt

import (
	"context"
	"errors"
)

var ErrNotRetryable = errors.New("Only failed fetch tasks can be retried here")
var ErrNotCancellable = errors.New("Only queued or waiting tasks can be cancelled")
var ErrRunNow = errors.New("Task is not eligible to run now")
var ErrRunNowStale = errors.New("Deployment target changed or is no longer available")
var ErrMissing = errors.New("Task not found")
var ErrFailureClosed = errors.New("This task is no longer an unresolved failure")
var ErrBaselineRecheck = errors.New("Only completed deployments with an unverified baseline can be rechecked")
var ErrReadinessUnavailable = errors.New("Readiness observation is unavailable")
var ErrReadinessRecheck = errors.New("Only finished unsuccessful readiness observations can be rechecked")
var ErrReadinessExecutor = errors.New("Executor no longer exists; cannot recheck the original deployment")

type Receipt struct {
	ID    int64  `json:"task_id"`
	State string `json:"status"`
}

type Commands interface {
	CancelTask(context.Context, string, int64) (bool, error)
	RunTaskNow(context.Context, string, int64) error
	RetryFetchTask(context.Context, string, int64) (Receipt, error)
	ResolveFailure(context.Context, string, int64, string) error
	RecheckBaseline(context.Context, string, int64) error
	RecheckReadiness(context.Context, string, int64) (Receipt, error)
}
