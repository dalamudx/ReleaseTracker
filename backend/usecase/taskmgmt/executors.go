package taskmgmt

import (
	"context"
	"errors"
)

var ErrExecutorMissing = errors.New("Executor not found")
var ErrExecutorDisabled = errors.New("Executor is missing or disabled")
var ErrRunUnavailable = errors.New("Executor configuration or current target is unavailable")
var ErrImageSourceRequired = errors.New("bind an enabled container image source before running this executor")
var ErrChooseImageSource = errors.New("multiple images match the selected tag; choose an explicit tracker source")
var ErrNoManualTarget = errors.New("no current confirmed image for the manual deployment")

type ExecutorRuns interface {
	RunExecutor(context.Context, string, int64) (Receipt, error)
}
