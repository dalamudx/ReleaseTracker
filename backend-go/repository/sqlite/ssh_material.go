package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// SSHMaterial resolves both sides from the same current database view. Never interpret a missing or deactivated jump host as permission for direct access.
func (q *Queue) SSHMaterial(ctx context.Context, id int64) (target runtimeconn.Material, proxy *runtimeconn.Material, err error) {
	err = q.transaction(ctx, func(tx *sql.Tx) error { var e error; target, proxy, e = q.sshMaterial(ctx, tx, id); return e })
	if err != nil {
		return runtimeconn.Material{}, nil, err
	}
	return
}
func (q *Queue) sshMaterial(ctx context.Context, tx *sql.Tx, id int64) (runtimeconn.Material, *runtimeconn.Material, error) {
	var zero runtimeconn.Material
	target, e := q.runtimeMaterial(ctx, tx.QueryRowContext, id)
	if e != nil {
		return zero, nil, e
	}
	if target.Kind != "ssh" || target.CredentialID == nil {
		return zero, nil, runtimeconn.ErrMaterial
	}
	v := target.Config["proxy_connection_id"]
	if v == nil {
		return target, nil, nil
	}
	n, ok := v.(json.Number)
	pid, pe := n.Int64()
	if !ok || pe != nil || pid < 1 || pid == id || target.Config["allow_proxy"] == true {
		return zero, nil, runtimeconn.ErrMaterial
	}
	p, e := q.runtimeMaterial(ctx, tx.QueryRowContext, pid)
	if e != nil {
		return zero, nil, e
	}
	if p.Kind != "ssh" || p.CredentialID == nil || p.Config["allow_proxy"] != true || p.Config["proxy_connection_id"] != nil {
		return zero, nil, runtimeconn.ErrMaterial
	}
	return target, &p, nil
}
