package sqlite

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"github.com/fernet/fernet-go"
)

// encodeSSHRecoverySnapshot returns only encrypted storage bytes and their integrity metadata. The caller must bind them to the executor/run and lock in its own transaction.
func (q *Queue) encodeSSHRecoverySnapshot(payload fields) ([]byte, string, error) {
	if payload == nil {
		return nil, "", errSnapshotIntegrity
	}
	b, e := json.Marshal(payload)
	if e != nil || len(b) > maxSnapshotBytes {
		return nil, "", errSnapshotIntegrity
	}
	token, e := fernet.EncryptAndSign(b, q.key)
	if e != nil {
		return nil, "", errSnapshotIntegrity
	}
	wire, e := legacyjson.SnapshotBytes(fields{"kind": "ssh_compose_encrypted_v1", "secret": string(token)})
	if e != nil || len(wire) > maxSnapshotBytes {
		return nil, "", errSnapshotIntegrity
	}
	sum := sha256.Sum256(wire)
	return wire, hex.EncodeToString(sum[:]), nil
}
