package recovery

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// Read is trusted adapter code. Observed and desired configurations are never accepted as HTTP input.
type Read func(context.Context, runtimeconn.Material, Object, Object) (Comparison, error)
type Receipt struct {
	ID    int64  `json:"task_id"`
	State string `json:"status"`
}
type Preview struct {
	ID         int64   `json:"snapshot_id"`
	Image      *string `json:"image_at_capture"`
	Integrity  string  `json:"integrity_status"`
	Valid      bool    `json:"snapshot_valid"`
	Validation *string `json:"validation_error"`
	Mutation   bool    `json:"mutation_performed"`
	Diff       *Diff   `json:"configuration_diff,omitempty"`
}
