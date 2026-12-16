package deployplan

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
)

// SSHDeploymentPoint is private worker evidence, never an API request or a write permit.
type SSHDeploymentPoint struct {
	Owner              deployenv.SSHProjectOwner
	Evidence           Evidence
	Snapshot, Baseline Object
	NoChange           bool
}

type SSHDeploymentResult struct {
	Skipped                bool
	Plan, ReadinessContext Object
}

type SSHDeploymentApply func(context.Context, deployenv.Material, *deployenv.Material, Object, deployenv.SSHProjectOwner, []byte, BoundServices, map[string]string, func(context.Context, SSHDeploymentPoint) error) (SSHDeploymentResult, error)
