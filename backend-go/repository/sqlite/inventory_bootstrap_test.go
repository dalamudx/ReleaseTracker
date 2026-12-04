package sqlite

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInventoryBootstrapRollback(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	const stamp = "2026-01-01T00:00:00"
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'old','now','now');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(10,71,'image','container','now','now');INSERT INTO source_release_observations(tracker_source_id,source_release_key,name,tag_name,version,url,prerelease,commit_sha,observed_at,created_at,updated_at) VALUES(10,'1.0','1.0','1.0','1.0','',0,'old','now','now','now');CREATE TRIGGER fail_selection BEFORE INSERT ON tracker_channel_selections BEGIN SELECT RAISE(ABORT,'injected bootstrap failure');END`)
	refresh := func() error {
		return q.transaction(ctx, func(tx *sql.Tx) error { return refreshSourceSelections(ctx, tx, 10, stamp) })
	}
	if err := refresh(); err == nil || !strings.Contains(err.Error(), "injected bootstrap failure") {
		t.Fatal(err)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM source_inventory_scans`)
	eqQuery(t, q, "0", `SELECT count(*) FROM source_current_candidates`)
	execQueue(t, q, `DROP TRIGGER fail_selection`)
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "0", `SELECT confirmed FROM source_current_candidates`)
	eqQuery(t, q, "pending", `SELECT state FROM tracker_channel_selections`)
	// A live observation no longer requires an audit alias to retain its confirmed digest.
	execQueue(t, q, `UPDATE source_inventory_scans SET origin='observed',updated_at='live';UPDATE source_current_candidates SET confirmed=1,payload=json_set(payload,'$.artifact_digest','sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa')`)
	if err := refresh(); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "ready", `SELECT state FROM tracker_channel_selections`)
	eqQuery(t, q, "observed", `SELECT origin FROM source_inventory_scans`)
}

func TestReleasedInventoryBootstrap(t *testing.T) {
	root := os.Getenv("RT_SOURCE_HISTORY_DB")
	if root == "" {
		t.Skip("requires the released source history oracle")
	}
	raw, err := os.ReadFile(filepath.Join(root, "bootstrap.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Container int64
		Phases    [][]struct {
			Source                int64
			Kind, State, Revision string
			Reason, Shown, Bound  *string
			Inventory             []fields
		}
	}
	if err = json.Unmarshal(raw, &fixture); err != nil || len(fixture.Phases) != 2 {
		t.Fatal(err)
	}
	q, err := OpenQueue(t.Context(), filepath.Join(root, "bootstrap"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	ctx := t.Context()
	stamp := "2026-02-01T00:00:00"
	for i, phase := range fixture.Phases {
		if len(phase) != 7 {
			t.Fatal("missing source cases")
		}
		if i == 1 {
			execQueue(t, q, `DELETE FROM source_release_alias_run_observations WHERE source_release_alias_id IN (SELECT id FROM source_release_aliases WHERE tracker_source_id=?)`, fixture.Container)
			execQueue(t, q, `DELETE FROM source_release_aliases WHERE tracker_source_id=?`, fixture.Container)
		}
		for _, s := range phase {
			t.Run(fmt.Sprintf("%d-%d-%s", i, s.Source, s.Kind), func(t *testing.T) {
				err := q.transaction(ctx, func(tx *sql.Tx) error {
					if err := refreshSourceSelections(ctx, tx, s.Source, stamp); err != nil {
						return err
					}
					p, handled, err := boundSelection(ctx, tx, s.Source, "stable")
					if err != nil {
						return err
					}
					if !handled || p["artifact_digest"] != stringValue(s.Bound) || (p != nil) != (s.State == "ready") {
						t.Fatalf("bound=%v handled=%t state=%s want digest=%v", p, handled, s.State, stringValue(s.Bound))
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				got, err := candidateProjection(ctx, q.db, s.Source)
				if err != nil {
					t.Fatal(err)
				}
				assertBindingJSON(t, s.Inventory, got)
				var state, rev string
				var shown, reason *string
				if err = q.db.QueryRow(`SELECT state,reason,revision,json_extract(release_payload,'$.tag_name') FROM tracker_channel_selections WHERE tracker_source_id=? AND channel_name='stable'`, s.Source).Scan(&state, &reason, &rev, &shown); err != nil {
					t.Fatal(err)
				}
				if state != s.State || rev != s.Revision || stringValue(reason) != stringValue(s.Reason) || stringValue(shown) != stringValue(s.Shown) {
					t.Fatalf("%s %v %s %v vs %s %v %s %v", state, stringValue(reason), rev, stringValue(shown), s.State, stringValue(s.Reason), s.Revision, stringValue(s.Shown))
				}
				eqQuery(t, q, "1", `SELECT count(*) FROM source_inventory_scans WHERE tracker_source_id=? AND origin='bootstrap' AND listed_at IS NULL`, s.Source)
			})
		}
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM pragma_foreign_key_check`)
}
