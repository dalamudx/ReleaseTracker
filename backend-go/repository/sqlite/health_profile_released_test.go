package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReleasedReadinessProfiles(t *testing.T) {
	root := os.Getenv("RT_FINALIZE_DIR")
	if root == "" {
		t.Skip("requires readiness-handoff oracle")
	}
	b, e := os.ReadFile(filepath.Join(root, "health-profiles.json"))
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Mode, Requested string
		Stored, Frozen  json.RawMessage
	}
	if json.Unmarshal(b, &cases) != nil || len(cases) != 11 {
		t.Fatal("incomplete health profiles")
	}
	q, _ := newTestQueue(t)
	ctx := t.Context()
	for _, v := range cases {
		t.Run(v.Mode+"-"+v.Requested, func(t *testing.T) {
			raw := string(v.Stored)
			saved, e := materialJSON(&raw)
			if e != nil {
				t.Fatal(e)
			}
			wantRaw := string(v.Frozen)
			want, e := materialJSON(&wantRaw)
			if e != nil {
				t.Fatal(e)
			}
			e = q.transaction(ctx, func(tx *sql.Tx) error {
				got, err := readinessOnlySnapshot(ctx, tx, saved, v.Mode, false)
				if want["strategy"] == "runtime_native" || want["strategy"] == "helm_status" || v.Mode == "container" && (want["strategy"] == "http" || want["strategy"] == "tcp") || (v.Mode == "container" || v.Mode == "docker_compose") && want["strategy"] == "auto" {
					if err != nil || !sameBindingJSON(got, want) {
						t.Fatalf("frozen profile differs: %v %v want %v", got, err, want)
					}
				} else if !errors.Is(err, errSnapshotUnsupported) {
					t.Fatal("derived probe was treated as native", got, err)
				}
				return nil
			})
			if e != nil {
				t.Fatal(e)
			}
		})
	}
}
