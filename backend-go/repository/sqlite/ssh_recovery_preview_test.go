package sqlite

import (
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/sshruntime"
	"os"
	"path/filepath"
	"testing"
)

func TestLiveReleasedSSHRecoveryPreflight(t *testing.T) {
	dir := os.Getenv("RT_WORKLOAD_DB")
	if os.Getenv("RT_SSH_QUEUE_PEER") == "" || dir == "" {
		t.Skip("requires released SSH recovery fixture")
	}
	var v struct {
		Snapshot int64
		Tasks    map[string]int64
	}
	b, e := os.ReadFile(filepath.Join(dir, "ssh-recover-tasks.json"))
	if e != nil || json.Unmarshal(b, &v) != nil || v.Snapshot < 1 || len(v.Tasks) != 2 {
		t.Fatal("missing recovery tasks")
	}
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	ctx := t.Context()
	for action, id := range v.Tasks {
		d, e := q.PreviewSSHRecoveryTask(ctx, id, sshruntime.ReviewOwnedRecovery)
		if e != nil || d.FileChange != (action == "restore_files") || d.RunningMatchesConfiguration != (action == "verify_and_unlock") {
			t.Fatal(action, e, d)
		}
		var n int
		if e = q.db.QueryRow(`SELECT count(*) FROM tasks WHERE id=? AND state='queued' AND attempts=0`, id).Scan(&n); e != nil || n != 1 {
			t.Fatal("recovery task consumed")
		}
	}
	eqQuery(t, q, "1", `SELECT locked FROM executor_snapshots WHERE id=?`, v.Snapshot)
	// Even a correctly encrypted old snapshot cannot authorize a now-unbound service.
	var executor int64
	if e = q.db.QueryRow(`SELECT executor_id FROM executor_snapshots WHERE id=?`, v.Snapshot).Scan(&executor); e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE executor_service_bindings SET service='another' WHERE executor_id=?`, executor)
	if _, e = q.PreviewSSHRecoveryTask(ctx, v.Tasks["restore_files"], func(context.Context, runtimeconn.Material, *runtimeconn.Material, fields, runtimeconn.SSHProjectOwner, fields, string) (runtimeconn.SSHRecoveryReview, error) {
		t.Fatal("changed binding reached SSH")
		return runtimeconn.SSHRecoveryReview{}, nil
	}); e == nil {
		t.Fatal("old service accepted")
	}
	execQueue(t, q, `UPDATE executor_service_bindings SET service='web' WHERE executor_id=?`, executor)
	called := 0
	read := func(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref fields, owner runtimeconn.SSHProjectOwner, payload fields, action string) (runtimeconn.SSHRecoveryReview, error) {
		called++
		execQueue(t, q, `UPDATE executor_snapshots SET locked=0 WHERE id=?`, v.Snapshot)
		return runtimeconn.SSHRecoveryReview{FileChange: true}, nil
	}
	for range 2 {
		if d, e := q.PreviewSSHRecoveryTask(ctx, v.Tasks["restore_files"], read); e == nil || d.FileChange || called != 1 {
			t.Fatal("unlocked or racing recovery snapshot authorized")
		}
	}
}
