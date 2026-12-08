package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	pool "github.com/dalamudx/ReleaseTracker/backend-go/usecase/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
	"github.com/fernet/fernet-go"
)

func TestDockerTLSQueueIdentity(t *testing.T) {
	q, _, _ := runExecutorFixture(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO credentials(id,name,type,token,created_at,updated_at) VALUES(99,'fixture','docker_runtime','','now','now');UPDATE runtime_connections SET config='{"socket":"tcp://127.0.0.1:2376","tls_verify":true}',credential_id=99`)
	for _, tc := range []struct {
		name, change string
		valid        bool
	}{{"explicit TLS", "", true}, {"plaintext", `UPDATE runtime_connections SET config=json_set(config,'$.tls_verify',json('false'))`, false}, {"missing credential", `UPDATE runtime_connections SET credential_id=NULL`, false}, {"wrong credential", `UPDATE credentials SET type='portainer_runtime' WHERE id=99`, false}, {"embedded credentials", `UPDATE runtime_connections SET config=json_set(config,'$.socket','tcp://user@127.0.0.1:2376')`, false}} {
		t.Run(tc.name, func(t *testing.T) {
			tx, e := q.db.BeginTx(ctx, nil)
			if e != nil {
				t.Fatal(e)
			}
			defer tx.Rollback()
			if tc.change != "" {
				if _, e = tx.Exec(tc.change); e != nil {
					t.Fatal(e)
				}
			}
			s, e := storedExecutorSnapshot(ctx, tx, 1, true)
			if (e == nil) != tc.valid || tc.valid && s.Connection["credential_id"] != int64(99) {
				t.Fatal("TLS queue identity", e)
			}
		})
	}
}

func prepareNativeQueueUpdate(t *testing.T, q *Queue, token, kind, digest, compose string) (taskmgmt.Receipt, *Claim, int64) {
	t.Helper()
	ctx := t.Context()
	if e := q.transaction(ctx, func(tx *sql.Tx) error {
		tag := "2.0"
		v := selection.Candidate{Release: discovery.Release{Tag: tag, Version: tag, Name: tag, Commit: &digest}, Kind: "container", Digest: &digest}
		if e := saveCandidates(ctx, tx, 10, "container", []string{tag}, []selection.Candidate{v}, "2026-01-02"); e != nil {
			return e
		}
		return refreshSourceSelections(ctx, tx, 10, "2026-01-02")
	}); e != nil {
		t.Fatal(e)
	}
	task, e := q.RunExecutor(ctx, token, 1)
	if e != nil {
		t.Fatal(e)
	}
	clients := pool.New(q, rt.NewEngine)
	defer clients.Shutdown(ctx)
	read := func(ctx context.Context, ex, task int64) (deployplan.Evidence, error) {
		if compose != "" {
			return q.ReviewComposeTask(ctx, ex, task, kind, rt.ContainerAdmissionReader(clients, ex))
		}
		return q.ReviewContainerDeploymentTask(ctx, ex, task, kind, rt.ContainerAdmissionReader(clients, ex))
	}
	cl := take(t, q, "deploy", 1, task.ID)
	ev, e := read(ctx, 1, task.ID)
	if e != nil {
		t.Fatal(e)
	}
	plan, e := q.StageDeployment(ctx, *cl, ev)
	if e != nil || plan == nil || plan.State != "pending" {
		t.Fatal("stage", e)
	}
	approveLiveTask(t, q, token, task.ID, plan.ID, plan.Fingerprint, read)
	cl = take(t, q, "deploy", 1, task.ID)
	if _, e = q.StartAttempt(ctx, *cl); e != nil {
		t.Fatal(e)
	}
	ev, e = read(ctx, 1, task.ID)
	if e != nil {
		t.Fatal(e)
	}
	run, e := q.PrepareDeploymentRun(ctx, *cl, ev)
	if e != nil {
		t.Fatal(e)
	}
	return task, cl, run
}
func TestDedicatedDockerQueueUpdate(t *testing.T) {
	dir := os.Getenv("RT_DOCKER_QUEUE_DIR")
	if dir == "" {
		t.Skip("requires dedicated DinD")
	}
	if filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") {
		t.Fatal("invalid fixture path")
	}
	q, token, _ := runExecutorFixture(t)
	ctx := t.Context()
	pin := os.Getenv("RT_APPROVED_PIN")
	repo, digest, ok := strings.Cut(pin, "@")
	if !ok || repo != "127.0.0.1:5000/review/app" {
		t.Fatal("invalid fixture manifest")
	}
	id := os.Getenv("RT_DOCKER_QUEUE_SOURCE")
	if !configDigest.MatchString(id) {
		t.Fatal("invalid fixture container")
	}
	sec := fields{}
	for k, file := range map[string]string{"ca_cert": "ca.pem", "client_cert": "cert.pem", "client_key": "key.pem"} {
		b, e := os.ReadFile(filepath.Join(dir, "certs/client", file))
		if e != nil {
			t.Fatal(e)
		}
		s, e := fernet.EncryptAndSign(b, q.key)
		if e != nil {
			t.Fatal(e)
		}
		sec[k] = string(s)
	}
	data, _ := json.Marshal(sec)
	execQueue(t, q, `INSERT INTO credentials(id,name,type,token,secrets,created_at,updated_at) VALUES(99,'dedicated','docker_runtime','',?,'now','now')`, string(data))
	execQueue(t, q, `UPDATE runtime_connections SET config='{"socket":"tcp://127.0.0.1:2376","tls_verify":true}',credential_id=99 WHERE id=1`)
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.registry','127.0.0.1:5000','$.image','review/app') WHERE id=10;UPDATE executors SET target_ref=json_object('mode','container','container_name','queue-source','container_id',?),image_selection_mode='use_tracker_image_and_tag',image_reference_mode='digest' WHERE id=1`, id)
	execQueue(t, q, `UPDATE executors SET health_check='{"readiness_enabled":true,"use_system_readiness_defaults":false,"strategy":"runtime_native","attempt_timeout_seconds":3,"interval_seconds":1,"probe_window_seconds":10,"readiness_timeout_seconds":90,"readiness_interval_seconds":1,"readiness_stable_seconds":1}'`)
	compose := os.Getenv("RT_DOCKER_QUEUE_COMPOSE")
	if compose != "" {
		execQueue(t, q, `UPDATE executors SET tracker_source_id=NULL,channel_name=NULL,target_ref='{"mode":"docker_compose","project":"review-group"}' WHERE id=1;INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'api',10,'stable','now','now'); UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.release_channels',json('[{"name":"stable","release_channel_key":"explicit","enabled":true}]')) WHERE id=10`)
	}
	task, cl, run := prepareNativeQueueUpdate(t, q, token, "docker", digest, compose)
	if compose != "" {
		testComposeQueueWrite(t, q, *cl, run, dir, pin, token, compose == "reject-second")
		return
	}
	execQueue(t, q, `CREATE TRIGGER reject_snapshot BEFORE INSERT ON executor_snapshots BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	if w, e := q.SubmitDockerContainer(ctx, *cl, run, rt.SubmitDockerContainer); e == nil || w.task != 0 {
		t.Fatal("missing snapshot did not block")
	}
	eqQuery(t, q, "false", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, task.ID)
	execQueue(t, q, `DROP TRIGGER reject_snapshot`)
	fail := os.Getenv("RT_DOCKER_FAIL_RECEIPT") == "1"
	if fail {
		execQueue(t, q, `CREATE TRIGGER reject_receipt BEFORE UPDATE ON tasks WHEN json_type(new.payload,'$.docker_submission.candidate_id') IS NOT NULL BEGIN SELECT RAISE(ABORT,'receipt'); END`)
	}
	w, e := q.SubmitDockerContainer(ctx, *cl, run, rt.SubmitDockerContainer)
	if w.task != task.ID || (e != nil) != fail {
		t.Fatal("submit", e)
	}
	if _, e := q.SubmitDockerContainer(ctx, *cl, run, rt.SubmitDockerContainer); e == nil {
		t.Fatal("replayed write")
	}
	if fail {
		if q.HandoffReadiness(ctx, w, Submission{}) == nil {
			t.Fatal("unconfirmed candidate handed off")
		}
		if ok, e := q.Finish(ctx, *cl, Completion{State: "needs_attention"}); e != nil || !ok {
			t.Fatal(e)
		}
	}
	if !fail {
		execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.container_id',?) WHERE id=1`, strings.Repeat("0", 64))
		if e = q.HandoffReadiness(ctx, w, Submission{}); e == nil {
			t.Fatal("overwrote concurrent rebind")
		}
		eqQuery(t, q, strings.Repeat("0", 64), `SELECT json_extract(target_ref,'$.container_id') FROM executors WHERE id=1`)
		execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.container_id',?) WHERE id=1`, id)
		if e = q.HandoffReadiness(ctx, w, Submission{Target: fields{"untrusted": true}}); e != nil {
			t.Fatal("native handoff", e)
		}
	}
	var path string
	if e = q.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); e != nil {
		t.Fatal(e)
	}
	q.Close()
	reader, e := OpenQueue(ctx, filepath.Dir(path))
	if e != nil {
		t.Fatal(e)
	}
	defer reader.Close()
	var sid int64
	var previous, approved, target string
	var cid sql.NullString
	if e = reader.db.QueryRow(`SELECT json_extract(result,'$.snapshot_id'),json_extract(payload,'$.docker_submission.previous_id'),json_extract(payload,'$.docker_submission.approved_image'),json_extract(payload,'$.docker_submission.target'),json_extract(payload,'$.docker_submission.candidate_id') FROM tasks WHERE id=?`, task.ID).Scan(&sid, &previous, &approved, &target, &cid); e != nil {
		t.Fatal(e)
	}
	s, e := reader.readRecoverySnapshot(ctx, 1, sid)
	if e != nil || s["container_id"] != id || previous != id || s["image"] != "fixture:old" || approved != pin || target != pin || cid.Valid == fail {
		t.Fatal("invalid persisted snapshot or receipt", e)
	}
	if fail {
		eqQuery(t, reader, "needs_attention:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, task.ID)
	} else if !configDigest.MatchString(cid.String) || os.WriteFile(filepath.Join(dir, "queue-receipt"), []byte(cid.String), 0600) != nil {
		t.Fatal("invalid receipt")
	}
	if !fail {
		for i := 0; i < 12; i++ {
			if _, e := reader.ObserveReadiness(ctx, nil); e != nil {
				t.Fatal(e)
			}
			if os.Getenv("RT_DOCKER_FAIL_RECEIPT") == "rebind" {
				var state string
				if e := reader.db.QueryRow(`SELECT state FROM deployment_observations WHERE task_id=?`, task.ID).Scan(&state); e != nil {
					t.Fatal(e)
				}
				if state == "finalizing" {
					execQueue(t, reader, `UPDATE executors SET target_ref=json_set(target_ref,'$.container_id',?) WHERE id=1`, id)
				}
			}
			if ok, e := reader.FinalizeReadiness(ctx); e != nil {
				t.Fatal(e)
			} else if ok {
				break
			}
			time.Sleep(time.Second)
		}
		if os.Getenv("RT_DOCKER_FAIL_RECEIPT") == "rebind" {
			eqQuery(t, reader, "needs_attention:readiness_superseded:1", `SELECT state||':'||error_code||':'||attempts FROM tasks WHERE id=?`, task.ID)
			eqQuery(t, reader, id, `SELECT json_extract(target_ref,'$.container_id') FROM executors WHERE id=1`)
			eqQuery(t, reader, "0", `SELECT count(*) FROM executor_notification_intents WHERE run_id=?`, run)
			return
		}
		eqQuery(t, reader, "succeeded:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, task.ID)
		eqQuery(t, reader, cid.String, `SELECT json_extract(target_ref,'$.container_id') FROM executors WHERE id=1`)
		if os.Getenv("RT_DOCKER_FAIL_RECEIPT") == "rollback" {
			preview, err := reader.PreviewKubeRollback(ctx, token, 1, sid, rt.ReadKubeRecovery)
			if err != nil || !preview.Valid || preview.Image == nil || *preview.Image != "fixture:old" || preview.Diff == nil || preview.Diff.Fingerprint == nil {
				t.Fatal("review saved update snapshot", err)
			}
			confirmed, err := reader.SubmitKubeRollback(ctx, token, 1, sid, *preview.Diff.Fingerprint, rt.ReadKubeRecovery)
			if err != nil {
				t.Fatal("submit rollback", err)
			}
			duplicate, err := reader.SubmitKubeRollback(ctx, token, 1, sid, *preview.Diff.Fingerprint, rt.ReadKubeRecovery)
			if err != nil || duplicate.ID != confirmed.ID {
				t.Fatal("duplicate rollback", err)
			}
			if err = reader.Close(); err != nil {
				t.Fatal(err)
			}
			recovered, err := OpenQueue(ctx, filepath.Dir(path))
			if err != nil {
				t.Fatal(err)
			}
			defer recovered.Close()
			claim := take(t, recovered, "recover", 1, confirmed.ID)
			if err = recovered.ExecuteClaimedKubeRecovery(ctx, *claim, rt.PrepareDockerRecovery); err != nil {
				t.Fatal("restore updated container", err)
			}
			eqQuery(t, recovered, "succeeded:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, confirmed.ID)
			eqQuery(t, recovered, "2", `SELECT count(*) FROM tasks`)
			var replacement string
			if err = recovered.db.QueryRow(`SELECT json_extract(target_ref,'$.container_id') FROM executors WHERE id=1`).Scan(&replacement); err != nil || !configDigest.MatchString(replacement) || replacement == id || replacement == cid.String {
				t.Fatal("restored binding", err)
			}
			if err = os.WriteFile(filepath.Join(dir, "restored-id"), []byte(replacement), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
}
