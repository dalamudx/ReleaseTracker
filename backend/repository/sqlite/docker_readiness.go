package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	rt "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
)

// A candidate ID alone is not an acknowledgement. Only the successful submitter can hand off.
func (q *Queue) dockerHandoff(ctx context.Context, w DeploymentWrite) (point, row fields, material deployenv.Material, err error) {
	var raw string
	key := "$.docker_submission"
	if w.podmanLineage != nil {
		key = "$.podman_submission"
	}
	err = q.db.QueryRowContext(ctx, `SELECT json_extract(payload,?) FROM tasks WHERE `+owned+` AND json_extract(result,'$.run_id')=?`, key, w.task, w.owner, epoch(q.now()), w.run).Scan(&raw)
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
	conn, ok := conf["deployment_environment_id"].(json.Number)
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
		if w.podmanLineage != nil {
			row, err = rt.ReadPodmanReplacement(ctx, material, point)
		} else {
			row, err = rt.ReadDockerReplacement(ctx, material, point)
		}
	}
	return
}

func (q *Queue) dockerDeploymentReadiness(ctx context.Context, executor, v fields) (fields, error) {
	point, _ := v["readiness_context"].(fields)
	ref, _ := executor["target_ref"].(fields)
	id := str(point["candidate_id"])
	kind := str(executor["deployment_environment_type"])
	if kind != "docker" && kind != "podman" || ref["mode"] != "container" || !configDigest.MatchString(id) {
		return nil, errWriteBlocked
	}
	load := func() (m deployenv.Material, e error) {
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			var raw string
			var conn int64
			err := tx.QueryRowContext(ctx, `SELECT json_extract(t.payload,?),e.deployment_environment_id FROM tasks t JOIN deployment_observations o ON o.task_id=t.id JOIN executors e ON e.id=o.executor_id WHERE o.run_id=? AND o.executor_id=? AND e.enabled=1 AND e.deployment_environment_type=? AND e.deployment_environment_id=? AND json_extract(e.target_ref,'$.container_id')=? AND coalesce(json_extract(e.target_ref,'$.container_name'),'')=? AND json_extract(e.target_ref,'$.mode')='container' AND t.kind='deploy' AND json_extract(t.result,'$.mutation_complete')=1`, "$."+kind+"_submission", v["run_id"], executor["id"], kind, executor["deployment_environment_id"], id, str(ref["container_name"])).Scan(&raw, &conn)
			if err != nil {
				return err
			}
			p, err := materialJSON(&raw)
			if err != nil || !reflect.DeepEqual(p, point) {
				return errPayloadChanged
			}
			if kind == "podman" {
				ok, e := podmanTransitionCurrent(ctx, tx, executor["id"], v["run_id"], id)
				if e != nil {
					return e
				}
				if !ok {
					return errPayloadChanged
				}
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
	read := rt.ReadDockerReplacement
	if kind == "podman" {
		read = rt.ReadPodmanReplacement
	}
	row, e := read(ctx, before, point)
	if e != nil {
		return nil, e
	}
	after, e := load()
	if e != nil || !reflect.DeepEqual(before, after) {
		return nil, errPayloadChanged
	}
	return readiness.DockerContainerResult(row, v, str(point["target"])), nil
}
