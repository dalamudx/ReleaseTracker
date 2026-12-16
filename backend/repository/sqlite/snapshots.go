package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
)

func (q *Queue) SnapshotPage(ctx context.Context, token string, executor int64, page, size int) (fields, error) {
	return q.readSnapshots(ctx, token, executor, nil, page, size)
}
func (q *Queue) SnapshotDetail(ctx context.Context, token string, executor, snapshot int64) (fields, error) {
	return q.readSnapshots(ctx, token, executor, &snapshot, 1, 1)
}

func (q *Queue) readSnapshots(ctx context.Context, token string, executor int64, snapshot *int64, page, size int) (fields, error) {
	tx, e := q.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if _, e = (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); e != nil {
		return nil, e
	}
	var runtime string
	e = tx.QueryRowContext(ctx, `SELECT deployment_environment_type FROM executors WHERE id=?`, executor).Scan(&runtime)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, taskmgmt.ErrExecutorMissing
	}
	if e != nil {
		return nil, e
	}
	if page < 1 || size < 1 || size > 100 {
		return nil, errors.New("invalid_snapshot_page")
	}
	var total int64
	if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM executor_snapshots WHERE executor_id=?`, executor).Scan(&total); e != nil {
		return nil, e
	}
	offset := int64(0)
	// An arbitrarily high page is empty, never an overflowing SQL offset.
	if int64(page-1) > total/int64(size) {
		offset = total
	} else {
		offset = int64(page-1) * int64(size)
	}
	where := ` WHERE executor_id=?`
	args := []any{maxSnapshotBytes * 8, executor}
	if snapshot != nil {
		where += ` AND id=?`
		args = append(args, *snapshot)
	}
	args = append(args, size, offset)
	rows, e := tx.QueryContext(ctx, `SELECT id,created_at,trigger,image_at_capture,executor_run_id,unredacted_persisted,locked,snapshot_format_version,snapshot_sha256,snapshot_size_bytes,CASE WHEN length(CAST(snapshot_data AS BLOB))<=? THEN snapshot_data END,(`+activeSnapshotTask+` ORDER BY t.id DESC LIMIT 1) FROM executor_snapshots`+where+` ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?`, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	items := []fields{}
	for rows.Next() {
		var id int64
		var created, trigger string
		var image, digest, raw *string
		var run, version, sizeBytes, task *int64
		var persisted, locked bool
		if e = rows.Scan(&id, &created, &trigger, &image, &run, &persisted, &locked, &version, &digest, &sizeBytes, &raw, &task); e != nil {
			return nil, e
		}
		if len(created) == 10 {
			created += "T00:00:00"
		}
		if _, created, e = legacyTime(created); e != nil {
			return nil, e
		}
		// This endpoint uses Python isoformat(), not the JSON encoder's UTC Z suffix.
		if strings.HasSuffix(created, "Z") {
			created = strings.TrimSuffix(created, "Z") + "+00:00"
		}
		data, parseErr := materialJSON(raw)
		if parseErr != nil || data == nil {
			data = fields{}
		}
		private := data["kind"] == "executor_encrypted_v1" || data["kind"] == "ssh_compose_encrypted_v1"
		if data["kind"] == "executor_encrypted_v1" {
			if decoded, err := q.decryptSnapshotObject(data); err == nil {
				data = decoded
			}
		}
		status := "invalid"
		if version == nil && digest == nil && sizeBytes == nil {
			status = "legacy_unverified"
		} else if parseErr == nil && raw != nil && version != nil && *version == 1 && digest != nil && len(*digest) == 64 && sizeBytes != nil && *sizeBytes >= 0 && *sizeBytes <= maxSnapshotBytes {
			canonical, err := legacyjson.SnapshotBytes(data)
			if err == nil && int64(len(canonical)) == *sizeBytes {
				sum := sha256.Sum256(canonical)
				if hex.EncodeToString(sum[:]) == *digest {
					status = "verified"
				}
			}
		}
		if status == "verified" && data["kind"] == "ssh_compose_encrypted_v1" {
			data, parseErr = q.decryptSnapshotObject(data)
			if parseErr != nil {
				status = "invalid"
			}
		}
		if !legacyjson.UpgradeSnapshot(data) {
			status = "invalid"
			data = fields{}
		}
		item := fields{"id": id, "created_at": created, "trigger": trigger, "image_at_capture": image, "executor_run_id": run, "unredacted_persisted": persisted, "locked": locked, "integrity_status": status, "snapshot_format_version": version, "snapshot_sha256": digest, "snapshot_size_bytes": sizeBytes}
		if status != "verified" {
			item["recovery_blocker"] = status
		} else {
			snapshotSummary(item, data, runtime, locked)
		}
		if task != nil {
			item["recovery_task_id"] = *task
		}
		if snapshot != nil {
			if private {
				// Never expose decrypted environment, scripts, Helm values, manifests or SSH files.
				item["snapshot_data"] = fields{}
			} else {
				item["snapshot_data"] = executormgmt.RedactSnapshot(data, runtime)
			}
		}
		items = append(items, item)
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	if snapshot != nil {
		if len(items) == 0 {
			return nil, taskmgmt.ErrSnapshotMissing
		}
		return items[0], nil
	}
	return fields{"items": items, "total": total, "page": page, "page_size": size}, nil
}
