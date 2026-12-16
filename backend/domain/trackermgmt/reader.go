package trackermgmt

import (
	"context"
	"errors"
)

var ErrSourceNotFound = errors.New("Tracker source not found")
var ErrChannelNotFound = errors.New("Release channel not found")

type HistoryFilter struct {
	Skip, Limit                 int
	Tracker, Search, SourceType string
	Prerelease                  *bool
	Recent                      bool
	Channel                     *string
}

type Reader interface {
	TrackerPage(context.Context, int, int, string, bool) (map[string]any, error)
	TrackerDetail(context.Context, string) (map[string]any, error)
	TrackerHistory(context.Context, string, int, int, string, *bool) (map[string]any, error)
	TrackerDiagnostics(context.Context, string, int64, string, int, int, string) (map[string]any, error)
}
