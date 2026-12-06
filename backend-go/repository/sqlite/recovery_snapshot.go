package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"strings"
	"unicode/utf8"
)

const maxSnapshotBytes = 2 << 20

var errSnapshotIntegrity = errors.New("snapshot_integrity_invalid")
var errLegacySnapshot = errors.New("legacy_unverified")

type snapshotIntegrityDetail string

func (e snapshotIntegrityDetail) Error() string { return string(e) }
func (e snapshotIntegrityDetail) Unwrap() error { return errSnapshotIntegrity }

func (q *Queue) decryptSnapshotObject(envelope fields) (fields, error) {
	token, ok := envelope["secret"].(string)
	if !ok {
		return nil, errSnapshotIntegrity
	}
	plain, e := decryptFernet(token, q.key)
	if e != nil || len(bytes.TrimSpace(plain)) == 0 || !utf8.Valid(plain) {
		return nil, errSnapshotIntegrity
	}
	raw := string(plain)
	v, e := materialJSON(&raw)
	if e != nil {
		return nil, errSnapshotIntegrity
	}
	return v, nil
}

// readRecoverySnapshot is private. Select by both IDs; neither a verified checksum nor a snapshot lock authorizes a remote write. SSH has its own logical envelope.
func (q *Queue) readRecoverySnapshot(ctx context.Context, executor, id int64) (fields, error) {
	return q.recoverySnapshot(ctx, q.db.QueryRowContext, executor, id)
}
func (q *Queue) recoverySnapshot(ctx context.Context, query rowQuery, executor, id int64) (fields, error) {
	return q.verifiedSnapshot(ctx, query, executor, id, false)
}

// SSH checksums cover the stored ciphertext envelope; generic snapshot checksums cover the decrypted object.
func (q *Queue) verifiedSnapshot(ctx context.Context, query rowQuery, executor, id int64, sshEnvelope bool) (fields, error) {
	var raw *string
	var version, size *int64
	var digest *string
	// Bound the stored envelope before transferring it to Go. JSON escaping (including surrogate pairs) can expand legacy plaintext relative to canonical UTF-8.
	e := query(ctx, `SELECT CASE WHEN length(CAST(snapshot_data AS BLOB))<=? THEN snapshot_data END,snapshot_format_version,snapshot_sha256,snapshot_size_bytes FROM executor_snapshots WHERE executor_id=? AND id=?`, maxSnapshotBytes*8, executor, id).Scan(&raw, &version, &digest, &size)
	if e != nil {
		return nil, e
	}
	if version == nil && size == nil && digest == nil {
		return nil, errLegacySnapshot
	}
	if version == nil || *version != 1 || size == nil || *size < 0 || *size > maxSnapshotBytes || digest == nil || len(*digest) != 64 || raw == nil {
		return nil, errSnapshotIntegrity
	}
	if !utf8.ValidString(*raw) || strings.TrimSpace(*raw) == "" {
		return nil, errSnapshotIntegrity
	}
	data, e := materialJSON(raw)
	if e != nil {
		return nil, errSnapshotIntegrity
	}
	if sshEnvelope != (data["kind"] == "ssh_compose_encrypted_v1") {
		return nil, errSnapshotIntegrity
	}
	if data["kind"] == "executor_encrypted_v1" {
		data, e = q.decryptSnapshotObject(data)
		if e != nil {
			return nil, e
		}
	}
	canonical, e := legacyjson.SnapshotBytes(data)
	if e != nil {
		return nil, errSnapshotIntegrity
	}
	if int64(len(canonical)) != *size {
		return nil, snapshotIntegrityDetail("snapshot size does not match persisted integrity metadata")
	}
	hash := sha256.Sum256(canonical)
	if hex.EncodeToString(hash[:]) != *digest {
		return nil, snapshotIntegrityDetail("snapshot digest does not match persisted data")
	}
	if sshEnvelope {
		return q.decryptSnapshotObject(data)
	}
	return data, nil
}
