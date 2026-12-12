package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReleasedSSHEnvelope(t *testing.T) {
	dir := os.Getenv("RT_RECOVERY_DB")
	if dir == "" {
		t.Skip("requires release snapshot fixture")
	}
	var v struct {
		ID      int64
		Payload fields
	}
	b, e := os.ReadFile(filepath.Join(dir, "ssh-snapshot.json"))
	if e != nil || json.Unmarshal(b, &v) != nil || v.ID <= 0 {
		t.Fatal("invalid fixture")
	}
	ctx := t.Context()
	q, e := OpenQueue(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	got, e := q.verifiedSnapshot(ctx, q.db.QueryRowContext, 1, v.ID, true)
	if e != nil || !sameBindingJSON(v.Payload, got) {
		t.Fatal("original SSH recovery bytes differ", e)
	}
	if _, e = q.readRecoverySnapshot(ctx, 1, v.ID); e != errSnapshotIntegrity {
		t.Fatal("accepted SSH envelope for generic recovery", e)
	}
	if _, e = q.verifiedSnapshot(ctx, q.db.QueryRowContext, 2, v.ID, true); e != sql.ErrNoRows {
		t.Fatal("wrong executor", e)
	}
	v.Payload["origin"] = "Go fixture"
	wire, sum, e := q.encodeSSHRecoverySnapshot(v.Payload)
	if e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE executor_snapshots SET snapshot_data=?,snapshot_sha256=?,snapshot_size_bytes=? WHERE executor_id=1 AND id=?`, string(wire), sum, len(wire), v.ID)
	for _, s := range []string{`UPDATE executor_snapshots SET snapshot_sha256=printf('%064d',0) WHERE id=?`, `UPDATE executor_snapshots SET snapshot_data=json_set(snapshot_data,'$.secret','broken') WHERE id=?`, `UPDATE executor_snapshots SET snapshot_size_bytes=snapshot_size_bytes-1 WHERE id=?`} {
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			if _, e := tx.ExecContext(ctx, s, v.ID); e != nil {
				return e
			}
			if got, e := q.verifiedSnapshot(ctx, tx.QueryRowContext, 1, v.ID, true); !errors.Is(e, errSnapshotIntegrity) || got != nil {
				t.Fatal("invalid envelope released", e)
			}
			return errPayloadChanged
		})
		if e != errPayloadChanged {
			t.Fatal(e)
		}
	}
}
