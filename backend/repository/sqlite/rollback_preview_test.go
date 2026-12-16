package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
)

func rollbackPreviewFixture(t *testing.T) (*Queue, string, int64, fields) {
	t.Helper()
	q, token, _ := runExecutorFixture(t)
	execQueue(t, q, `UPDATE deployment_environments SET type='kubernetes',config='{"namespace":"fixture","in_cluster":true}';UPDATE executors SET deployment_environment_type='kubernetes',tracker_source_id=NULL,channel_name=NULL,target_ref='{"mode":"kubernetes_workload","namespace":"fixture","kind":"Deployment","name":"fixture"}';INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'web',10,'stable','now','now')`)
	image := "nginx@sha256:" + strings.Repeat("a", 64)
	spec := fields{"replicas": json.Number("1"), "template": fields{"spec": fields{"containers": []any{fields{"name": "web", "image": image}}}}}
	snap := fields{"mode": "kubernetes_workload", "deployment_environment_type": "kubernetes", "namespace": "fixture", "kind": "Deployment", "name": "fixture", "recovery_scope": "workload_spec", "containers": fields{"web": image}, "workload": fields{"metadata": fields{"uid": "one"}, "api_spec": spec}}
	raw, e := legacyjson.SnapshotBytes(snap)
	if e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `INSERT INTO executor_snapshots(id,executor_id,snapshot_data,trigger,snapshot_format_version,snapshot_sha256,snapshot_size_bytes,created_at,updated_at) VALUES(1,1,?,'pre_update',1,?,?,'2026-01-01','2026-01-01')`, string(raw), fmt.Sprintf("%x", sha256.Sum256(raw)), len(raw))
	return q, token, 1, spec
}

func TestRollbackPreviewEngineIntegrity(t *testing.T) {
	q, token, _ := runExecutorFixture(t)
	execQueue(t, q, `INSERT INTO executor_snapshots(id,executor_id,snapshot_data,trigger,snapshot_format_version,snapshot_sha256,snapshot_size_bytes,created_at,updated_at) VALUES(1,1,'{}','pre_update',1,printf('%064d',0),2,'2026-01-01','2026-01-01')`)
	read := func(context.Context, deployenv.Material, fields, fields) (recovery.Comparison, error) {
		t.Fatal("integrity-only review contacted a runtime")
		return recovery.Comparison{}, nil
	}
	for _, kind := range []string{"docker", "podman"} {
		execQueue(t, q, `UPDATE executors SET deployment_environment_type=? WHERE id=1`, kind)
		execQueue(t, q, `UPDATE executor_snapshots SET snapshot_sha256=printf('%064d',0) WHERE id=1`)
		p, err := q.PreviewKubeSnapshot(t.Context(), token, 1, nil, true, read)
		if err != nil || p.ID != 1 || p.Valid || p.Integrity != "invalid" || p.Diff != nil || p.Mutation {
			t.Fatal(kind, p, err)
		}
		execQueue(t, q, `UPDATE executor_snapshots SET snapshot_sha256=? WHERE id=1`, fmt.Sprintf("%x", sha256.Sum256([]byte("{}"))))
		p, err = q.PreviewKubeSnapshot(t.Context(), token, 1, nil, true, read)
		if err != nil || p.Valid || p.Integrity != "invalid" || p.Validation == nil || *p.Validation != "snapshot must be a non-empty dict" || p.Diff != nil || p.Mutation {
			t.Fatal(kind, p, err)
		}
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
}
func TestArchivedSnapshotKeepsReviewAndIntegrity(t *testing.T) {
	q, token, id, spec := rollbackPreviewFixture(t)
	ctx := t.Context()
	read := func(context.Context, deployenv.Material, fields, fields) (recovery.Comparison, error) {
		return recovery.NewComparison("one", recovery.ProjectSpec(spec), recovery.ProjectSpec(spec)), nil
	}
	preview := func() string {
		p, err := q.PreviewKubeSnapshot(ctx, token, 1, &id, true, read)
		if err != nil || !p.Valid || p.Diff == nil || p.Diff.Fingerprint == nil {
			t.Fatal(p, err)
		}
		return *p.Diff.Fingerprint
	}
	want := preview()
	snap, err := q.recoverySnapshot(ctx, q.db.QueryRowContext, 1, id)
	if err != nil {
		t.Fatal(err)
	}
	snap["runtime_type"] = "kubernetes"
	delete(snap, "deployment_environment_type")
	raw, err := legacyjson.SnapshotBytes(snap)
	if err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `UPDATE executor_snapshots SET snapshot_data=?,snapshot_sha256=?,snapshot_size_bytes=? WHERE id=1`, string(raw), fmt.Sprintf("%x", sha256.Sum256(raw)), len(raw))
	if preview() != want {
		t.Fatal("field rename changed the approved recovery")
	}
	item, err := q.SnapshotDetail(ctx, token, 1, id)
	if err != nil || item["integrity_status"] != "verified" {
		t.Fatal(item, err)
	}
	data := item["snapshot_data"].(fields)
	if data["deployment_environment_type"] != "kubernetes" || data["runtime_type"] != nil {
		t.Fatal("snapshot detail did not translate the archived type")
	}
	eqQuery(t, q, string(raw), `SELECT snapshot_data FROM executor_snapshots WHERE id=1`)
	execQueue(t, q, `UPDATE executor_snapshots SET snapshot_data=replace(snapshot_data,'runtime_type','deployment_environment_type') WHERE id=1`)
	if _, err = q.recoverySnapshot(ctx, q.db.QueryRowContext, 1, id); err == nil {
		t.Fatal("accepted a modified snapshot")
	}
}
func TestArchivedEncryptedComposeSnapshot(t *testing.T) {
	q, token, _ := runExecutorFixture(t)
	ctx := t.Context()
	base := fields{"runtime_type": "docker", "mode": "docker_compose", "snapshots": []any{fields{"runtime_type": "docker"}}}
	var id int64
	if err := q.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = q.insertEncryptedSnapshot(ctx, tx, 1, 0, "manual", "2026-01-01", nil, base)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, err := q.recoverySnapshot(ctx, q.db.QueryRowContext, 1, id)
	if err != nil || got["deployment_environment_type"] != "docker" || got["snapshots"].([]any)[0].(fields)["deployment_environment_type"] != "docker" {
		t.Fatal("encrypted Compose snapshot was not upgraded", err)
	}
	item, err := q.SnapshotDetail(ctx, token, 1, id)
	if err != nil || item["integrity_status"] != "verified" || len(item["snapshot_data"].(fields)) != 0 {
		t.Fatal("encrypted snapshot must remain private", err)
	}
}
func TestRollbackPreviewNoRuntimeOrQueueWrite(t *testing.T) {
	q, token, id, spec := rollbackPreviewFixture(t)
	execQueue(t, q, `INSERT INTO executor_snapshots(id,executor_id,snapshot_data,trigger,snapshot_format_version,snapshot_sha256,snapshot_size_bytes,created_at,updated_at) SELECT 2,executor_id,snapshot_data,trigger,snapshot_format_version,snapshot_sha256,snapshot_size_bytes,created_at,updated_at FROM executor_snapshots WHERE id=1`)
	read := func(context.Context, deployenv.Material, fields, fields) (recovery.Comparison, error) {
		t.Fatal("metadata preview contacted runtime")
		return recovery.Comparison{}, nil
	}
	for _, selected := range []*int64{&id, nil} {
		p, e := q.PreviewKubeSnapshot(t.Context(), token, 1, selected, false, read)
		want := id
		if selected == nil {
			want = 2
		}
		if e != nil || !p.Valid || p.ID != want || p.Diff != nil || p.Mutation {
			t.Fatal(p, e)
		}
	}
	p, e := q.PreviewKubeSnapshot(t.Context(), token, 1, &id, true, func(context.Context, deployenv.Material, fields, fields) (recovery.Comparison, error) {
		return recovery.NewComparison("one", recovery.ProjectSpec(spec), recovery.ProjectSpec(spec)), nil
	})
	if e != nil || !p.Valid || p.Diff == nil || p.Diff.Fingerprint == nil {
		t.Fatal("missing current review", p, e)
	}
	execQueue(t, q, `UPDATE executor_snapshots SET snapshot_sha256=printf('%064d',0) WHERE id=1`)
	p, e = q.PreviewKubeSnapshot(t.Context(), token, 1, &id, true, read)
	if e != nil || p.Valid || p.Integrity != "invalid" || p.Diff != nil || p.Validation == nil {
		t.Fatal("bad snapshot preview", p, e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_run_history`)
}

func TestRollbackPreviewRechecksAfterReadFailure(t *testing.T) {
	for _, label := range []string{"unavailable", "revoked", "binding", "snapshot"} {
		t.Run(label, func(t *testing.T) {
			q, token, id, _ := rollbackPreviewFixture(t)
			read := func(context.Context, deployenv.Material, fields, fields) (recovery.Comparison, error) {
				switch label {
				case "revoked":
					execQueue(t, q, `DELETE FROM sessions`)
				case "binding":
					execQueue(t, q, `UPDATE executors SET description='changed'`)
				case "snapshot":
					execQueue(t, q, `UPDATE executor_snapshots SET snapshot_sha256=printf('%064d',0) WHERE id=1`)
				}
				return recovery.Comparison{}, errors.New("private fixture credential")
			}
			p, e := q.PreviewKubeSnapshot(t.Context(), token, 1, &id, true, read)
			if label == "unavailable" {
				if e != nil || p.Valid || p.Validation == nil || strings.Contains(*p.Validation, "private") {
					t.Fatal(p, e)
				}
			} else if e == nil || p.Diff != nil || p.Valid {
				t.Fatal("stale preview accepted", p, e)
			}
			if label == "revoked" && !errors.Is(e, identity.ErrRevoked) {
				t.Fatal("revocation hidden", e)
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
		})
	}
}
