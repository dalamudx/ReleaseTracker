package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strconv"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
)

func TestAuditHistoryIdentity(t *testing.T) {
	c := selection.Candidate{Release: discovery.Release{Tag: "v3", Version: "3", AppVersion: point("2"), ChartVersion: point(" 3.1-ABC ")}}
	key, err := auditHistoryKey("helm", c)
	if err != nil || key != "3.1-abc" {
		t.Fatal(key, err)
	}
	c.Commit = point(" ABC ")
	c.Digest = point("different")
	key, err = auditHistoryKey("helm", c)
	if err != nil || key != "abc" || *auditArtifact(c) != "different" {
		t.Fatal(key, err)
	}
	c.AppVersion = nil
	if _, err = auditHistoryKey("helm", c); err == nil {
		t.Fatal("missing app version")
	}
	if sameOptional(nil, point("")) {
		t.Fatal("lost missing value")
	}
}

func TestReleasedRetainedHistory(t *testing.T) {
	dir := os.Getenv("RT_RETAINED_TEST_DB")
	if dir == "" {
		t.Skip("run compat/run-oracle.sh retained-readback for the released, pruned database")
	}
	ctx := t.Context()
	q, err := OpenQueue(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	raw, err := os.ReadFile("../../compat/candidates/retained_history.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Summary struct {
			Source int64 `json:"source_id"`
			Target string
			Kept   []string
			Page   fields
		}
		Cases []struct {
			Name        string
			Quota       int
			Unconfirmed bool
			Items       []selection.Candidate
			Admitted    []string
		}
	}
	if err = json.Unmarshal(raw, &fixture); err != nil || len(fixture.Cases) != 7 {
		t.Fatal(err)
	}
	id := fixture.Summary.Source
	preview := Preview{db: q.db}
	page, err := preview.Current(ctx, "history", nil)
	if err != nil {
		t.Fatal(err)
	}
	latest, ok := page["latest_release"].(fields)
	if !ok {
		t.Fatal("no displayed target")
	}
	for k, want := range fixture.Summary.Page {
		if latest[k] != want {
			t.Fatalf("page field %s: got %v want %v", k, latest[k], want)
		}
	}
	r, err := q.db.QueryContext(ctx, `SELECT s.tag_name FROM tracker_release_history h JOIN source_release_history s ON s.id=h.primary_source_release_history_id WHERE h.aggregate_tracker_id=(SELECT aggregate_tracker_id FROM aggregate_tracker_sources WHERE id=?) AND h.merged_into_tracker_release_history_id IS NULL ORDER BY s.tag_name`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var kept []string
	for r.Next() {
		var tag string
		if err = r.Scan(&tag); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, tag)
	}
	if err = r.Err(); err != nil || !reflect.DeepEqual(kept, fixture.Summary.Kept) {
		t.Fatal("history projection", kept, err)
	}
	r.Close()
	for _, tc := range fixture.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			ctx := t.Context()
			tx, err := q.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if _, err = tx.ExecContext(ctx, `UPDATE settings SET value=? WHERE key='system.release_history_retention_count'`, strconv.Itoa(tc.Quota)); err != nil {
				t.Fatal(err)
			}
			if tc.Unconfirmed {
				if _, err = tx.ExecContext(ctx, `UPDATE source_current_candidates SET confirmed=0 WHERE tracker_source_id=? AND tag_name=?`, id, tc.Items[0].Tag); err != nil {
					t.Fatal(err)
				}
			}
			got, err := auditChanges(ctx, tx, id, "container", tc.Items)
			if err != nil {
				t.Fatal(err)
			}
			tags := make([]string, 0, len(got))
			for _, c := range got {
				tags = append(tags, c.Tag)
			}
			if !reflect.DeepEqual(tags, tc.Admitted) {
				t.Fatalf("got %v, want %v", tags, tc.Admitted)
			}
			checkRetainedTarget(t, ctx, tx, id, fixture.Summary.Target)
		})
	}
	// Reconstruct a genuinely pruned ledger. A read must not revive either tombstone or authorize a lost pointer.
	for _, table := range []string{"tracker_channel_selections", "source_current_candidates", "source_inventory_scans"} {
		execQueue(t, q, `DELETE FROM `+table+` WHERE tracker_source_id=?`, id)
	}
	if err = q.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := unboundManualImage(ctx, tx, "history"); !errors.Is(err, errInventoryBackfill) {
			t.Fatalf("legacy display authorized: %v", err)
		}
		return refreshSourceSelections(ctx, tx, id, "2026-01-01T00:00:00")
	}); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, fixture.Summary.Target, `SELECT group_concat(tag_name) FROM source_current_candidates WHERE tracker_source_id=?`, id)
	digest := fixture.Summary.Page["digest"].(string)
	check := func(ready bool) {
		t.Helper()
		page, err := preview.Current(ctx, "history", nil)
		if err != nil {
			t.Fatal(err)
		}
		latest, ok := page["latest_release"].(fields)
		if !ok || latest["version"] != fixture.Summary.Target || latest["digest"] != digest {
			t.Fatal("lost display", latest)
		}
		if err = q.transaction(ctx, func(tx *sql.Tx) error {
			p, handled, e := boundSelection(ctx, tx, id, "stable")
			if e != nil {
				return e
			}
			if !handled || (p != nil) != ready || ready && p["artifact_digest"] != digest {
				t.Fatalf("bound %v ready=%t", p, ready)
			}
			target, e := unboundManualImage(ctx, tx, "history")
			if ready {
				if e != nil {
					return e
				}
				assertBindingJSON(t, []string{fixture.Summary.Target, digest}, target["target"])
			} else if !errors.Is(e, errNoManualTarget) {
				t.Fatalf("legacy manual target after pointer loss: %v %v", target, e)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check(true)
	execQueue(t, q, `DELETE FROM source_release_alias_run_observations WHERE source_release_alias_id IN (SELECT id FROM source_release_aliases WHERE tracker_source_id=?)`, id)
	execQueue(t, q, `DELETE FROM source_release_aliases WHERE tracker_source_id=?`, id)
	check(false)
	eqQuery(t, q, "ready", `SELECT state FROM tracker_channel_selections WHERE tracker_source_id=?`, id)
	eqQuery(t, q, "0", `SELECT count(*) FROM pragma_foreign_key_check`)
}
func checkRetainedTarget(t *testing.T, ctx context.Context, tx *sql.Tx, id int64, want string) {
	t.Helper()
	p, known, err := boundSelection(ctx, tx, id, "stable")
	if err != nil || !known || str(p["tag_name"]) != want {
		t.Fatalf("bound tag=%v known=%t err=%v", p["tag_name"], known, err)
	}
	var key string
	if err = tx.QueryRowContext(ctx, `SELECT "table" FROM pragma_foreign_key_check LIMIT 1`).Scan(&key); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("foreign key check: %s %v", key, err)
	}
}
