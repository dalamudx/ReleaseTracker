package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/sshruntime"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReleasedSSHRestoreFileTask(t *testing.T) {
	exerciseSSHRecoveryTask(t, "restore_files", "files_restored", "1")
}
func TestReleasedSSHUnlockTask(t *testing.T) {
	exerciseSSHRecoveryTask(t, "verify_and_unlock", "verified", "0")
}
func exerciseSSHRecoveryTask(t *testing.T, action, status, locked string) {
	dir := os.Getenv("RT_WORKLOAD_DB")
	if os.Getenv("RT_SSH_QUEUE_PEER") == "" || dir == "" {
		t.Skip("requires isolated fixture")
	}
	var v struct {
		Snapshot int64
		Tasks    map[string]int64
	}
	b, e := os.ReadFile(filepath.Join(dir, "ssh-recover-tasks.json"))
	if e != nil || json.Unmarshal(b, &v) != nil || v.Tasks[action] == 0 {
		t.Fatal("missing original recovery task")
	}
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	ctx := t.Context()
	if action == "restore_files" {
		// Settle the separate synthetic readiness handoff only in the disposable copy.
		execQueue(t, q, `UPDATE deployment_observations SET state='completed' WHERE state='waiting'; UPDATE tasks SET state='succeeded',owner=NULL,lease_until=NULL WHERE id IN (SELECT task_id FROM deployment_observations WHERE state='completed'); UPDATE executor_run_history SET status='success',finished_at='2026-01-01' WHERE id IN (SELECT run_id FROM deployment_observations WHERE state='completed')`)
		for _, mode := range []string{"other-owner", "rebind", "ack-lost", "restart", "same-engine", "other-engine"} {
			t.Run(mode, func(t *testing.T) {
				copy, e := OpenQueue(ctx, cloneFetchSnapshot(t, q, dir))
				if e != nil {
					t.Fatal(e)
				}
				defer copy.Close()
				c := take(t, copy, "recover", 1, v.Tasks[action])
				if mode == "same-engine" || mode == "other-engine" {
					key := c.ResourceKey
					if mode == "other-engine" {
						key = "deployment-mutations:engine:" + strings.Repeat("f", 64)
					}
					peer := seedQueuedDeploy(t, copy, key, `{"executor_id":0}`, copy.now())
					execQueue(t, copy, `UPDATE tasks SET state='needs_attention',result='{"mutation_started":true}' WHERE id=?`, peer)
				}
				writes := 0
				apply := func(ctx context.Context, m runtimeconn.Material, j *runtimeconn.Material, ref fields, owner runtimeconn.SSHProjectOwner, p fields, act string, checkpoint func(context.Context) error) error {
					if mode == "rebind" {
						execQueue(t, copy, `UPDATE executors SET description='fixture drift' WHERE id=(SELECT json_extract(payload,'$.executor_id') FROM tasks WHERE id=?)`, c.ID)
					}
					if e := checkpoint(ctx); e != nil {
						return e
					}
					writes++
					if mode == "restart" {
						if _, e := copy.RecoverExpired(ctx, true); e != nil {
							return e
						}
					}
					return errors.New("fixture lost acknowledgement")
				}
				if mode == "other-owner" {
					c.Owner = "old-owner"
				}
				if e = copy.ExecuteClaimedSSHRecovery(ctx, *c, apply); e == nil {
					t.Fatal("accepted", mode)
				}
				if mode == "other-owner" || mode == "rebind" || mode == "same-engine" {
					if writes != 0 {
						t.Fatal("unauthorized write")
					}
					eqQuery(t, copy, "0", `SELECT attempts FROM tasks WHERE id=?`, c.ID)
				} else {
					if writes != 1 {
						t.Fatal("write count", writes)
					}
					eqQuery(t, copy, "needs_attention", `SELECT state FROM tasks WHERE id=?`, c.ID)
					eqQuery(t, copy, "1", `SELECT json_extract(result,'$.mutation_started') FROM tasks WHERE id=?`, c.ID)
				}
				eqQuery(t, copy, "1", `SELECT locked FROM executor_snapshots WHERE id=?`, v.Snapshot)
			})
		}
	}
	c, e := q.Claim(ctx, "recover", time.Minute, 1)
	if e != nil || c == nil || c.ID != v.Tasks[action] {
		t.Fatal("wrong recovery task", e, c)
	}
	if e = q.ExecuteClaimedSSHRecovery(ctx, *c, sshruntime.ApplyOwnedRecovery); e != nil {
		t.Fatal(action, e)
	}
	eqQuery(t, q, locked, `SELECT locked FROM executor_snapshots WHERE id=?`, v.Snapshot)
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks t JOIN task_attempts a ON a.task_id=t.id AND a.attempt=t.attempts WHERE t.id=? AND t.state='succeeded' AND a.state='succeeded' AND t.owner IS NULL AND a.finished_at IS NOT NULL AND a.result=t.result AND json_extract(t.result,'$.status')=? AND json_type(t.result,'$.containers_restored')='false' AND json_extract(t.result,'$.lock_retained')=CAST(? AS INTEGER)`, c.ID, status, locked)
	if e = q.ExecuteClaimedSSHRecovery(ctx, *c, sshruntime.ApplyOwnedRecovery); e == nil {
		t.Fatal("settled claim reused")
	}
	if action == "restore_files" {
		if _, e = q.PreviewSSHRecoveryTask(ctx, v.Tasks["verify_and_unlock"], sshruntime.ReviewOwnedRecovery); e == nil {
			t.Fatal("running image changed with file restore")
		}
	}
}
