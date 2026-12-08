package sqlite

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)

func TestBindPodmanWrite(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	id := strings.Repeat("a", 64)
	cfg := fields{"name": "fixture"}
	snap := fields{"runtime_type": "podman", "container_id": id, "container_name": "fixture", "create_config": cfg}
	owner := map[string]string{"releasetracker.io/managed-by": "install", "releasetracker.io/target-id": "executor:4", "releasetracker.io/schema": "1", "releasetracker.io/deployment-id": "20"}
	var binding fields
	bind := func(tx *sql.Tx) error {
		var err error
		binding, err = bindPodmanWrite(ctx, tx, 4, snap, owner, 10)
		return err
	}
	fail := errors.New("capture failed")
	if err := q.transaction(ctx, func(tx *sql.Tx) error {
		if e := bind(tx); e != nil {
			return e
		}
		return fail
	}); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM podman_target_lineages`)
	cfg["labels"] = fields{"releasetracker.io/schema": "1"}
	if q.transaction(ctx, bind) == nil {
		t.Fatal("partial markers established")
	}
	delete(cfg, "labels")
	for i := 0; i < 2; i++ {
		if e := q.transaction(ctx, bind); e != nil {
			t.Fatal(e)
		}
		if binding["target_fingerprint"] != "638641b70a6b07f9a23bfc4524ace4616844c116494492401e4e23f174b4eca0" {
			t.Fatal("wrong released fingerprint")
		}
	}
	if err := q.transaction(ctx, func(tx *sql.Tx) error {
		msg, err := podmanSnapshotLineage(ctx, tx, 4, fields{"podman_target_lineage": binding})
		if msg != "" {
			t.Fatal(msg)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	snap["container_id"] = strings.Repeat("b", 64)
	if q.transaction(ctx, bind) == nil {
		t.Fatal("accepted recycled name")
	}
	snap["container_id"] = id
	cfg["labels"] = fields{"releasetracker.io/schema": "1", "releasetracker.io/managed-by": "install", "releasetracker.io/target-id": "executor:4"}
	if q.transaction(ctx, bind) == nil {
		t.Fatal("unrecorded marker transition")
	}
	eqQuery(t, q, "1", `SELECT generation FROM podman_target_lineages WHERE executor_id=4`)
}
