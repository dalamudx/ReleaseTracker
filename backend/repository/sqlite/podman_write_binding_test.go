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
	snap := fields{"deployment_environment_type": "podman", "container_id": id, "container_name": "fixture", "create_config": cfg}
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

func TestBindPodmanComposeMembers(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	owner := map[string]string{"releasetracker.io/managed-by": "fixture", "releasetracker.io/target-id": "executor:4", "releasetracker.io/deployment-id": "20", "releasetracker.io/schema": "1"}
	ref := fields{"mode": "docker_compose", "project": "review", "services": []any{"api"}}
	row := func(id, name, svc string) fields {
		return fields{"deployment_environment_type": "podman", "compose_project": "review", "compose_service": svc, "container_id": strings.Repeat(id, 64), "container_name": name, "create_config": fields{"name": name, "labels": fields{"io.podman.compose.project": "review", "com.docker.compose.service": svc}}}
	}
	a, w := row("a", "api-1", "api"), row("b", "worker", "worker")
	snap := fields{"mode": "docker_compose", "deployment_environment_type": "podman", "project": "review", "snapshots": []any{w, a}}
	bind := func(tx *sql.Tx) error {
		b, e := bindPodmanCompose(ctx, tx, 4, ref, snap, owner, 10)
		if e == nil && (b["target_fingerprint"] != "a219ca83af5ff531eea77d8aa6200a96ec79e39dd964930122d8c2a5ba8b0c59" || len(b["members"].([]any)) != 2 || b["members"].([]any)[0].(fields)["replica"] != "api-1") {
			t.Fatal("wrong group identity")
		}
		return e
	}
	fail := errors.New("snapshot rejected")
	if e := q.transaction(ctx, func(tx *sql.Tx) error {
		if e := bind(tx); e != nil {
			return e
		}
		return fail
	}); !errors.Is(e, fail) {
		t.Fatal(e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM podman_target_lineages`)
	for _, order := range [][]any{{w, a}, {a, w}} {
		snap["snapshots"] = order
		if e := q.transaction(ctx, bind); e != nil {
			t.Fatal(e)
		}
	}
	w["container_id"] = strings.Repeat("c", 64)
	if e := q.transaction(ctx, bind); !errors.Is(e, errPayloadChanged) {
		t.Fatal("accepted replacement of unbound peer", e)
	}
	eqQuery(t, q, "1", `SELECT generation FROM podman_target_lineages WHERE executor_id=4`)
}
