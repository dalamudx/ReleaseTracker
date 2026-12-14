package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/helmrelease"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
)

type captureInputs struct {
	executor deploymentSnapshot
	material runtimeconn.Material
	lastRun  int64
}

func (q *Queue) captureInputs(ctx context.Context, tx *sql.Tx, token string, executor int64) (v captureInputs, err error) {
	if _, err = (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); err != nil {
		return v, err
	}
	var busy bool
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(h.id),0),COALESCE(MAX(h.status IN ('queued','running','health_checking')),0)
		FROM executors e LEFT JOIN executor_run_history h ON h.executor_id=e.id WHERE e.id=? GROUP BY e.id`, executor).Scan(&v.lastRun, &busy)
	if errors.Is(err, sql.ErrNoRows) {
		return v, taskmgmt.ErrExecutorMissing
	}
	if err != nil || busy {
		return v, taskmgmt.ErrSnapshotCapture
	}
	v.executor, err = readExecutorSnapshot(ctx, tx, executor, true, true)
	if err != nil {
		return v, taskmgmt.ErrSnapshotCapture
	}
	if objMode(v.executor.Executor["target_ref"]) == "container" {
		// A named container must still match the saved native ID.
		saved, e := executorSavedConfig(ctx, tx, executor)
		if e != nil {
			return v, e
		}
		v.executor.Executor["target_ref"] = saved["target_ref"]
	}
	v.material, err = q.runtimeMaterial(ctx, tx.QueryRowContext, v.executor.Executor["runtime_connection_id"].(int64))
	if err != nil {
		return v, taskmgmt.ErrSnapshotCapture
	}
	return v, nil
}

func (q *Queue) CaptureSnapshot(ctx context.Context, token string, executor int64, note string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var before captureInputs
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var e error
		before, e = q.captureInputs(ctx, tx, token, executor)
		return e
	})
	if err != nil {
		return 0, err
	}
	ref := before.executor.Executor["target_ref"].(fields)
	m := before.material
	var snap fields
	switch m.Kind {
	case "docker", "podman":
		snap, err = captureEngineSnapshot(ctx, m, ref)
	case "portainer":
		snap, err = q.capturePortainerSnapshot(ctx, executor, m, ref)
	case "ssh":
		snap, err = q.captureSSHSnapshot(ctx, executor, m, ref)
	case "kubernetes":
		snap, err = captureKubeSnapshot(ctx, m, ref)
	}
	if err != nil || snap == nil {
		return 0, taskmgmt.ErrSnapshotCapture
	}
	if note != "" {
		snap["note"] = note
	}
	var id int64
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		after, e := q.captureInputs(ctx, tx, token, executor)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(before, after) {
			return taskmgmt.ErrSnapshotCapture
		}
		date := q.now().Local().Format("2006-01-02T15:04:05.999999")
		if m.Kind == "ssh" {
			id, e = q.insertSSHHistorySnapshot(ctx, tx, executor, 0, "manual", date, snap)
			return e
		}
		if m.Kind == "docker" || m.Kind == "podman" {
			if e = q.bindEngineSnapshot(ctx, tx, executor, after.executor, snap); e != nil {
				return taskmgmt.ErrSnapshotCapture
			}
		}
		id, e = q.insertEncryptedSnapshot(ctx, tx, executor, 0, "manual", date, snapshotImage(snap), snap)
		return e
	})
	return id, err
}

func captureKubeSnapshot(ctx context.Context, m runtimeconn.Material, ref fields) (fields, error) {
	ns := str(ref["namespace"])
	if ref["mode"] == "helm_release" {
		r, err := helmrelease.Open(m, helmrelease.Target{Namespace: ns, Name: str(ref["release_name"]), Chart: str(ref["chart_name"])})
		if err != nil {
			return nil, err
		}
		s, err := r.Snapshot(ctx)
		if err != nil || s.Facts.Status != "deployed" || recovery.ValidateHelmSnapshot(ref, s.RecoverySnapshot()) != "" {
			return nil, taskmgmt.ErrSnapshotCapture
		}
		return s.RecoverySnapshot(), nil
	}
	k, err := runtimeprobe.NewKubernetes(m)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	return k.WorkloadAdmissionSnapshot(ctx, runtimeprobe.WorkloadRef{Namespace: ns, Kind: str(ref["kind"]), Name: str(ref["name"])})
}
