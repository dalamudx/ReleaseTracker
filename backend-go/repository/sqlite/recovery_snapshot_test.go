package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReleasedRecoverySnapshot(t *testing.T) {
	dir := os.Getenv("RT_RECOVERY_DB")
	if dir == "" {
		t.Skip("requires recovery-snapshot oracle")
	}
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	var cases []struct {
		Label, State string
		Executor, ID int64
	}
	b, e := os.ReadFile(filepath.Join(dir, "snapshots.json"))
	if e != nil || json.Unmarshal(b, &cases) != nil || len(cases) != 9 {
		t.Fatal("invalid snapshot oracle", e)
	}
	for _, c := range cases {
		t.Run(c.Label, func(t *testing.T) {
			if c.Label == "ciphertext" {
				var original string
				if e := q.db.QueryRowContext(t.Context(), `SELECT snapshot_data FROM executor_snapshots WHERE id=?`, c.ID).Scan(&original); e != nil {
					t.Fatal(e)
				}
				defer execQueue(t, q, `UPDATE executor_snapshots SET snapshot_data=? WHERE id=?`, original, c.ID)
				execQueue(t, q, `UPDATE executor_snapshots SET snapshot_data='{"kind":"executor_encrypted_v1","secret":"broken"}' WHERE id=?`, c.ID)
			}
			data, e := q.readRecoverySnapshot(t.Context(), c.Executor, c.ID)
			state := "verified"
			switch {
			case errors.Is(e, sql.ErrNoRows):
				state = "missing"
			case errors.Is(e, errLegacySnapshot):
				state = "legacy_unverified"
			case errors.Is(e, errSnapshotIntegrity):
				state = "invalid"
			case e != nil:
				t.Fatal(e)
			}
			if state != c.State || e != nil && data != nil {
				t.Fatal(state, c.State)
			}
			if state == "verified" && (data["namespace"] != "fixture" || data["large"] != json.Number("309485009821345068724781056")) {
				t.Fatal("private data mismatch")
			}
		})
	}
}
