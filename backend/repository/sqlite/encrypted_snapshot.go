package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"github.com/fernet/fernet-go"
)

func (q *Queue) insertEncryptedSnapshot(ctx context.Context, tx *sql.Tx, executor, run int64, trigger, date string, image any, base fields) (int64, error) {
	b, e := legacyjson.SnapshotBytes(base)
	if e != nil || len(b) > maxSnapshotBytes {
		return 0, errSnapshotIntegrity
	}
	token, e := fernet.EncryptAndSign(b, q.key)
	if e != nil {
		return 0, errSnapshotIntegrity
	}
	envelope, _ := json.Marshal(fields{"kind": "executor_encrypted_v1", "secret": string(token)})
	hash := sha256.Sum256(b)
	r, e := tx.ExecContext(ctx, `INSERT INTO executor_snapshots(executor_id,executor_run_id,trigger,image_at_capture,snapshot_data,unredacted_persisted,created_at,updated_at,snapshot_format_version,snapshot_size_bytes,snapshot_sha256) VALUES(?,NULLIF(?,0),?,?,?,1,?,?,1,?,?)`, executor, run, trigger, image, string(envelope), date, date, len(b), hex.EncodeToString(hash[:]))
	if e != nil {
		return 0, e
	}
	return r.LastInsertId()
}
