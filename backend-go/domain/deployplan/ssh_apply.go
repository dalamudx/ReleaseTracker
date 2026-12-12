package deployplan

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// SSHDeploymentPoint is private worker evidence, never an API request or a write permit.
type SSHDeploymentPoint struct {
	Owner              runtimeconn.SSHProjectOwner
	Evidence           Evidence
	Snapshot, Baseline Object
	NoChange           bool
}

type SSHDeploymentResult struct {
	Skipped                bool
	Plan, ReadinessContext Object
}

type SSHDeploymentApply func(context.Context, runtimeconn.Material, *runtimeconn.Material, Object, runtimeconn.SSHProjectOwner, []byte, BoundServices, map[string]string, func(context.Context, SSHDeploymentPoint) error) (SSHDeploymentResult, error)
