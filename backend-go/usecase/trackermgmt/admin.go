package trackermgmt

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
)

type Receipt struct {
	ID    int64  `json:"task_id"`
	State string `json:"status"`
}

var ErrMissing = errors.New("Tracker not found")
var ErrDisabled = errors.New("Tracker is disabled")
var ErrSources = errors.New("Tracker source is missing or disabled")

type Commands interface {
	Check(context.Context, string) (Receipt, error)
	Save(context.Context, *string, Config) (map[string]any, error)
	Delete(context.Context, string) (map[string]any, error)
}
type Store interface {
	AdminTransaction(context.Context, func(identity.Access, Commands) error) error
}
type Admin struct{ Store Store }

func (a Admin) Check(ctx context.Context, token, name string) (Receipt, error) {
	var receipt Receipt
	err := a.Store.AdminTransaction(ctx, func(access identity.Access, w Commands) error {
		if _, e := access.Read(ctx, token, true); e != nil {
			return e
		}
		var e error
		receipt, e = w.Check(ctx, name)
		return e
	})
	if err != nil {
		return Receipt{}, err
	}
	return receipt, nil
}
