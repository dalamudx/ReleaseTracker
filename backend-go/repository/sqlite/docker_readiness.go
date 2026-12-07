package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
)

// A candidate ID alone is not an acknowledgement. Only the successful submitter can hand off.
func (q *Queue) dockerHandoff(ctx context.Context, w DeploymentWrite) (point, row fields, material runtimeconn.Material, err error) {
	var raw string
	err = q.db.QueryRowContext(ctx, `SELECT json_extract(payload,'$.docker_submission') FROM tasks WHERE `+owned+` AND json_extract(result,'$.run_id')=?`, w.task, w.owner, epoch(q.now()), w.run).Scan(&raw)
	if err != nil {
		return
	}
	point, err = materialJSON(&raw)
	if err != nil {
		return
	}
	if point["candidate_id"] != w.dockerCandidate {
		err = errWriteBlocked
		return
	}
	conf, e := materialJSON(&w.config)
	if e != nil {
		err = e
		return
	}
	conn, ok := conf["runtime_connection_id"].(json.Number)
	if !ok {
		err = errWriteBlocked
		return
	}
	id, e := conn.Int64()
	if e != nil {
		err = e
		return
	}
	material, err = q.RuntimeMaterial(ctx, id)
	if err == nil {
		fingerprint, e := material.Fingerprint()
		if e != nil || fingerprint != w.dockerMaterial {
			err = errPayloadChanged
			return
		}
		row, err = rt.ReadDockerReplacement(ctx, material, point)
	}
	return
}

func (q *Queue) dockerDeploymentReadiness(ctx context.Context, executor, v fields) (fields, error) {
	point, _ := v["readiness_context"].(fields)
	ref, _ := executor["target_ref"].(fields)
	id := str(point["candidate_id"])
	if executor["runtime_type"] != "docker" || ref["mode"] != "container" || !configDigest.MatchString(id) {
		return nil, errWriteBlocked
	}
	load := func() (m runtimeconn.Material, e error) {
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			var raw string
			var conn int64
			err := tx.QueryRowContext(ctx, `SELECT json_extract(t.payload,'$.docker_submission'),e.runtime_connection_id FROM tasks t JOIN deployment_observations o ON o.task_id=t.id JOIN executors e ON e.id=o.executor_id WHERE o.run_id=? AND o.executor_id=? AND e.enabled=1 AND e.runtime_type='docker' AND e.runtime_connection_id=? AND json_extract(e.target_ref,'$.container_id')=? AND coalesce(json_extract(e.target_ref,'$.container_name'),'')=? AND json_extract(e.target_ref,'$.mode')='container' AND t.kind='deploy' AND json_extract(t.result,'$.mutation_complete')=1`, v["run_id"], executor["id"], executor["runtime_connection_id"], id, str(ref["container_name"])).Scan(&raw, &conn)
			if err != nil {
				return err
			}
			p, err := materialJSON(&raw)
			if err != nil || !reflect.DeepEqual(p, point) {
				return errPayloadChanged
			}
			m, err = q.runtimeMaterial(ctx, tx.QueryRowContext, conn)
			return err
		})
		return
	}
	before, e := load()
	if e != nil {
		return nil, e
	}
	row, e := rt.ReadDockerReplacement(ctx, before, point)
	if e != nil {
		return nil, e
	}
	after, e := load()
	if e != nil || !reflect.DeepEqual(before, after) {
		return nil, errPayloadChanged
	}
	return readiness.DockerContainerResult(row, v, str(point["target"])), nil
}
