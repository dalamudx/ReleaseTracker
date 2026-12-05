package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// SSHMaterial resolves both sides from the same current database view. Never interpret a missing or deactivated jump host as permission for direct access.
func (q *Queue) SSHMaterial(ctx context.Context, id int64) (runtimeconn.Material, *runtimeconn.Material, error) {
	var target runtimeconn.Material
	var proxy *runtimeconn.Material
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		var e error
		target, e = q.runtimeMaterial(ctx, tx.QueryRowContext, id)
		if e != nil {
			return e
		}
		if target.Kind != "ssh" || target.CredentialID == nil {
			return runtimeconn.ErrMaterial
		}
		v := target.Config["proxy_connection_id"]
		if v == nil {
			return nil
		}
		n, ok := v.(json.Number)
		pid, pe := n.Int64()
		if !ok || pe != nil || pid < 1 || pid == id || target.Config["allow_proxy"] == true {
			return runtimeconn.ErrMaterial
		}
		p, e := q.runtimeMaterial(ctx, tx.QueryRowContext, pid)
		if e != nil {
			return e
		}
		if p.Kind != "ssh" || p.CredentialID == nil || p.Config["allow_proxy"] != true || p.Config["proxy_connection_id"] != nil {
			return runtimeconn.ErrMaterial
		}
		proxy = &p
		return nil
	})
	if e != nil {
		return runtimeconn.Material{}, nil, e
	}
	return target, proxy, nil
}
