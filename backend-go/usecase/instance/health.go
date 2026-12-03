package instance

import (
	"context"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/instance"
)

// Readiness checks only installed, read-only dependencies; absence is never success.
func Readiness(ctx context.Context, check func(context.Context) error) instance.Health {
	if check == nil || check(ctx) != nil {
		return instance.Unavailable
	}
	return instance.OK
}
