package sqlite

import (
	"context"
	"database/sql"
)

// Read the released models, not a deployment baseline: the latter drops the container ID when a name exists.
func (q *Queue) engineReviewInputs(ctx context.Context, tx *sql.Tx, id int64, kind string) (s deploymentSnapshot, err error) {
	s.Executor, err = executorSavedConfig(ctx, tx, id)
	if err != nil {
		return s, err
	}
	mode := objMode(s.Executor["target_ref"])
	if s.Executor["runtime_type"] != kind || mode != "container" && !(kind == "docker" && mode == "docker_compose") {
		return s, errSnapshotUnsupported
	}
	connID, ok := s.Executor["runtime_connection_id"].(int64)
	if !ok {
		return s, errSnapshotUnsupported
	}
	bindings := s.Executor["service_bindings"].([]fields)
	items := make([]any, len(bindings))
	for i, item := range bindings {
		items[i] = item
	}
	s.Executor["service_bindings"] = items
	s.Health = s.Executor["health_check"].(fields)
	s.Connection, err = modelRow(ctx, tx, `SELECT id,name,type,enabled,config,credential_id,secrets,description FROM runtime_connections WHERE id=?`, connID)
	if err != nil {
		return s, err
	}
	if s.Connection["type"] != kind {
		return s, errSnapshotUnsupported
	}
	s.Connection["enabled"] = s.Connection["enabled"] == int64(1)
	for _, key := range []string{"config", "secrets"} {
		v, e := objectField(s.Connection, key)
		if e != nil {
			return s, e
		}
		if key == "secrets" {
			if _, e = q.decodeMaterial(v); e != nil {
				return s, e
			}
		}
		s.Connection[key] = v
	}
	return s, nil
}
