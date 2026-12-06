package executormgmt

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

type ImageRead func(context.Context, runtimeconn.Material, map[string]any) (map[string]any, error)

type ConfigurationReader interface {
	ExecutorConfiguration(context.Context, string, int64, ImageRead) (map[string]any, error)
}
