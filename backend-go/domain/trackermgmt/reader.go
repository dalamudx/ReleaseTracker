package trackermgmt

import "context"

type Reader interface {
	TrackerPage(context.Context, int, int, string) (map[string]any, error)
	TrackerDetail(context.Context, string) (map[string]any, error)
}
