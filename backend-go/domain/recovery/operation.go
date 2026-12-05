package recovery

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// Prepared holds the same immutable Kubernetes review used to compare the administrator's fingerprint. Submit once, then use read-only verification.
type Prepared interface {
	Comparison() Comparison
	Baseline() Object
	Submit(context.Context, func(context.Context) error) error
	Verify(context.Context, Object) (bool, error)
	Close() error
}
type Prepare func(context.Context, runtimeconn.Material, Object, Object) (Prepared, error)
