// Package currentview defines the read-only public current release projections.
package currentview

import (
	"context"
	"errors"
)

var ErrTrackerNotFound = errors.New("tracker not found")
var ErrChannelNotFound = errors.New("channel not found")

type Filter struct {
	Tracker, Search, Channel *string
	Prerelease               *bool
	Limit                    int
}
type Reader interface {
	Current(context.Context, string, *string) (map[string]any, error)
	Latest(context.Context, Filter) ([]map[string]any, error)
}
