package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"reflect"
)

func (q *Queue) DiscoverSSHProjects(ctx context.Context, token string, body []byte, read deployenv.SSHDiscoveryRead) (deployenv.ProjectDiscovery, error) {
	var zero deployenv.ProjectDiscovery
	var target deployenv.Material
	var jump *deployenv.Material
	load := func(tx *sql.Tx) (deployenv.Material, *deployenv.Material, error) {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); e != nil {
			return deployenv.Material{}, nil, e
		}
		var v map[string]json.RawMessage
		var id json.Number
		if json.Unmarshal(body, &v) != nil || len(v) != 1 || json.Unmarshal(v["deployment_environment_id"], &id) != nil {
			return deployenv.Material{}, nil, deployenv.ErrDiscoverRequest
		}
		n, e := id.Int64()
		if e != nil || n <= 0 {
			return deployenv.Material{}, nil, deployenv.ErrDiscoverRequest
		}
		var kind string
		var enabled bool
		e = tx.QueryRowContext(ctx, `SELECT type,enabled FROM deployment_environments WHERE id=?`, n).Scan(&kind, &enabled)
		if errors.Is(e, sql.ErrNoRows) {
			return deployenv.Material{}, nil, deployenv.ErrConnectionMissing
		}
		if e != nil {
			return deployenv.Material{}, nil, e
		}
		if kind != "ssh" || !enabled {
			return deployenv.Material{}, nil, deployenv.ErrSSHRequired
		}
		return q.sshMaterial(ctx, tx, n)
	}
	if e := q.transaction(ctx, func(tx *sql.Tx) error { var e error; target, jump, e = load(tx); return e }); e != nil {
		return zero, e
	}
	if read == nil {
		return zero, deployenv.ErrDiscoverFailed
	}
	v, e := read(ctx, target, jump)
	if e != nil {
		return zero, deployenv.ErrDiscoverFailed
	}
	e = q.transaction(ctx, func(tx *sql.Tx) error {
		m, j, e := load(tx)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(target, m) || !reflect.DeepEqual(jump, j) {
			return deployenv.ErrDiscoverFailed
		}
		for i := range v.Items {
			item := &v.Items[i]
			key := v.EngineKeys[item.Engine]
			var owner deployenv.ProjectOwner
			e := tx.QueryRowContext(ctx, `SELECT id,name FROM (SELECT e.id,e.name,0 AS priority FROM ssh_compose_ownership o JOIN executors e ON e.id=o.executor_id WHERE o.runtime_key=? AND o.runtime_key<>'' AND o.project=? UNION ALL SELECT id,name,1 FROM executors WHERE deployment_environment_type='ssh' AND deployment_environment_id=? AND json_extract(target_ref,'$.project')=?) ORDER BY priority,id LIMIT 1`, key, item.Project, m.ID, item.Project).Scan(&owner.ID, &owner.Name)
			item.Owner = nil
			item.Verified = key != ""
			if e == nil {
				item.Owner = &owner
			} else if !errors.Is(e, sql.ErrNoRows) {
				return e
			}
		}
		return nil
	})
	if e != nil {
		return zero, e
	}
	return v, nil
}
