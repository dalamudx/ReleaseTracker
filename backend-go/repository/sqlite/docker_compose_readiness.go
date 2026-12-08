package sqlite

import (
	"context"
	"database/sql"
	"encoding/hex"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
)

func (q *Queue) composeObservationPoint(ctx context.Context, tx *sql.Tx, task, executor, run int64) (fields, runtimeconn.Material, error) {
	var zero runtimeconn.Material
	var raw, identity string
	var complete bool
	var kind string
	if e := tx.QueryRowContext(ctx, `SELECT coalesce(json_extract(payload,'$.docker_compose_submission'),json_extract(payload,'$.podman_compose_submission')),CASE WHEN json_type(payload,'$.podman_compose_submission') IS NULL THEN 'docker' ELSE 'podman' END,json_extract(payload,'$.config_identity'),coalesce(json_extract(result,'$.mutation_complete'),0) FROM tasks WHERE id=? AND kind='deploy' AND json_extract(payload,'$.executor_id')=? AND json_extract(result,'$.run_id')=? AND json_type(result,'$.mutation_started')='true' AND (json_type(payload,'$.docker_compose_submission') IS NULL OR json_type(payload,'$.podman_compose_submission') IS NULL)`, task, executor, run).Scan(&raw, &kind, &identity, &complete); e != nil {
		return nil, zero, e
	}
	point, e := materialJSON(&raw)
	if e != nil {
		return nil, zero, e
	}
	s, e := storedExecutorSnapshot(ctx, tx, executor, true)
	if e != nil {
		return nil, zero, e
	}
	if s.Identity != identity || s.Executor["runtime_type"] != kind || objMode(s.Executor["target_ref"]) != "docker_compose" {
		return nil, zero, errPayloadChanged
	}
	m, e := q.runtimeMaterial(ctx, tx.QueryRowContext, s.Executor["runtime_connection_id"].(int64))
	if e != nil {
		return nil, zero, e
	}
	fp, e := m.Fingerprint()
	if e != nil || hex.EncodeToString(fp[:]) != point["connection_fingerprint"] {
		return nil, zero, errPayloadChanged
	}
	if kind == "podman" {
		b, _ := point["lineage"].(fields)
		if !complete {
			e = checkPodmanBindingMode(ctx, tx, executor, "docker_compose", b)
		} else {
			var valid bool
			e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM podman_target_lineages l JOIN podman_target_lineage_transitions s ON s.executor_id=l.executor_id AND s.to_generation=l.generation AND s.new_members=l.members WHERE l.executor_id=? AND l.mode='docker_compose' AND l.target_id=? AND l.target_fingerprint=? AND s.executor_run_id=? AND s.from_generation=? AND l.generation=s.from_generation+1)`, executor, b["target_id"], b["target_fingerprint"], run, b["generation"]).Scan(&valid)
			if e == nil && !valid {
				return nil, zero, errPayloadChanged
			}
		}
		if e != nil {
			return nil, zero, e
		}
	}
	return point, m, nil
}

func (q *Queue) composeNativeRead(ctx context.Context, task, executor, run int64) (point, row fields, m runtimeconn.Material, err error) {
	load := func() (p fields, v runtimeconn.Material, e error) {
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			var e error
			p, v, e = q.composeObservationPoint(ctx, tx, task, executor, run)
			return e
		})
		return
	}
	point, m, err = load()
	if err != nil {
		return
	}
	row, err = rt.ReadDockerComposeReplacements(ctx, m, []byte(q.jwtSecret), point)
	if err != nil {
		return
	}
	after, material, e := load()
	if e != nil || !reflect.DeepEqual(point, after) || !reflect.DeepEqual(m, material) {
		return nil, nil, m, errPayloadChanged
	}
	return
}

func (q *Queue) composeDeploymentReadiness(ctx context.Context, executor, v fields) (fields, error) {
	var task, ex, run int64
	if e := q.db.QueryRowContext(ctx, `SELECT o.task_id,o.executor_id,o.run_id FROM deployment_observations o JOIN tasks t ON t.id=o.task_id WHERE o.run_id=? AND o.executor_id=? AND t.kind='deploy' AND json_extract(t.result,'$.mutation_complete')=1`, v["run_id"], executor["id"]).Scan(&task, &ex, &run); e != nil {
		return nil, e
	}
	p, current, _, e := q.composeNativeRead(ctx, task, ex, run)
	if e != nil {
		return nil, e
	}
	if !reflect.DeepEqual(p, v["readiness_context"]) {
		return nil, errPayloadChanged
	}
	return readiness.DockerComposeResult(current, v), nil
}
