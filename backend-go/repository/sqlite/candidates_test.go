package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
)

type ledgerStep struct {
	Name, Kind, State             string
	Reason, Shown, Logical, Bound *string
	Listed, Aliases               []string
	Items                         []selection.Candidate
	Inventory                     []fields
}

func candidateProjection(ctx context.Context, db *sql.DB, id int64) ([]fields, error) {
	rs, err := db.QueryContext(ctx, `SELECT tag_name,listed,confirmed,payload FROM source_current_candidates WHERE tracker_source_id=? ORDER BY tag_name`, id)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := []fields{}
	for rs.Next() {
		var tag, raw string
		var listed, confirmed bool
		if err = rs.Scan(&tag, &listed, &confirmed, &raw); err != nil {
			return nil, err
		}
		var m fields
		if err = json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, err
		}
		got := fields{"tag": tag, "listed": listed, "confirmed": confirmed}
		for _, k := range []string{"version", "app_version", "chart_version", "artifact_digest", "commit_sha", "registry_pushed_at", "prerelease"} {
			got[k] = m[k]
		}
		out = append(out, got)
	}
	return out, rs.Err()
}

func stringValue(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}
func TestReleasedCandidateLedger(t *testing.T) {
	q, dir := newTestQueue(t)
	export := os.Getenv("RT_CANDIDATE_TEST_EXPORT")
	if export != "" {
		if err := os.Mkdir(export, 0700); err != nil {
			t.Fatal(err)
		}
		key, err := os.ReadFile(filepath.Join(dir, "system-secrets.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(export, "system-secrets.json"), key, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	raw, err := os.ReadFile("../../compat/candidates/release.json")
	if err != nil {
		t.Fatal(err)
	}
	var steps []ledgerStep
	if err = json.Unmarshal(raw, &steps); err != nil || len(steps) != 16 {
		t.Fatal(len(steps), err)
	}
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(72,'observed','2025-01-01','2025-01-01')`)
	ids := map[string]int64{"container": 17, "helm": 18, "gitlab": 19}
	for kind, id := range ids {
		cfg := map[string]any{"release_channels": []fields{{"release_channel_key": "stable", "name": "stable", "type": "release"}}}
		switch kind {
		case "container":
			cfg["image"] = "nginx"
			cfg["registry"] = "registry.invalid"
		case "helm":
			cfg["chart"] = "demo"
			cfg["repo"] = "https://helm.invalid"
		case "gitlab":
			cfg["project"] = "group/demo"
		}
		config, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		execQueue(t, q, `INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(?,72,?,?,?,'2025-01-01','2025-01-01')`, id, kind, kind, string(config))
	}
	for i, c := range steps {
		t.Run(c.Name, func(t *testing.T) {
			id := ids[c.Kind]
			stamp := fmt.Sprintf("2025-01-01T00:00:%02d.000001", i)
			for j := range c.Items {
				v := &c.Items[j]
				v.Tracker = "observed"
				v.Name = v.Tag
				if v.Version == "" {
					v.Version = v.Tag
				}
			}
			if err := q.transaction(ctx, func(tx *sql.Tx) error {
				if err := saveCandidates(ctx, tx, id, c.Kind, c.Listed, c.Items, stamp); err != nil {
					return err
				}
				return refreshSourceSelections(ctx, tx, id, stamp)
			}); err != nil {
				t.Fatal(err)
			}
			preview := Preview{db: q.db}
			snapshots, err := preview.readSelections(ctx, 72)
			if err != nil {
				t.Fatal(err)
			}
			var bound *string
			if err = q.transaction(ctx, func(tx *sql.Tx) error {
				p, initialized, e := boundSelection(ctx, tx, id, "stable")
				if e == nil && !initialized {
					t.Fatal("missing inventory evidence")
				}
				if p != nil {
					v := str(p["tag_name"])
					if str(p["selection_revision"]) == "" {
						t.Fatal("missing target revision")
					}
					bound = &v
				}
				return e
			}); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, s := range snapshots {
				if s.SourceID != id {
					continue
				}
				found = true
				var tag *string
				aliases := []string{}
				if s.Payload != nil {
					v := str(s.Payload["tag_name"])
					tag = &v
					aliases, err = strList(s.Payload["aliases"])
					if err != nil {
						t.Fatal(err)
					}
				}
				if s.State != c.State || !reflect.DeepEqual(s.Payload["logical_version"], stringValue(c.Logical)) || !reflect.DeepEqual(s.Reason, c.Reason) || !reflect.DeepEqual(tag, c.Shown) || !reflect.DeepEqual(bound, c.Bound) || !reflect.DeepEqual(aliases, c.Aliases) {
					t.Fatalf("state=%s reason=%v tag=%v logical=%v bound=%v aliases=%v", s.State, stringValue(s.Reason), stringValue(tag), s.Payload["logical_version"], stringValue(bound), aliases)
				}
			}
			if export != "" {
				execQueue(t, q, `VACUUM INTO ?`, filepath.Join(export, fmt.Sprintf("%02d.db", i)))
			}
			if !found {
				t.Fatal("missing snapshot")
			}
			got, err := candidateProjection(ctx, q.db, id)
			if err != nil || !reflect.DeepEqual(got, c.Inventory) {
				t.Fatalf("%s: error=%v\n got %v\nwant %v", c.Name, err, got, c.Inventory)
			}
			var generation, origin string
			var lastList *string
			if err = q.db.QueryRowContext(ctx, `SELECT updated_at,origin,listed_at FROM source_inventory_scans WHERE tracker_source_id=?`, id).Scan(&generation, &origin, &lastList); err != nil || origin != "observed" || generation != stamp || c.Listed != nil && (lastList == nil || *lastList != stamp) || c.Kind != "container" && lastList != nil {
				t.Fatal("invalid inventory marker", err)
			}
		})
	}
	// A malformed batch after pruning must roll back the inventory marker and every alias update.
	const stamp = "2025-01-02T00:00:00"
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		return saveCandidates(ctx, tx, 17, "container", []string{"broken"}, []selection.Candidate{{}}, stamp)
	})
	if err == nil {
		t.Fatal("invalid batch committed")
	}
	got, err := candidateProjection(ctx, q.db, 17)
	if err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	var count int
	if err = q.db.QueryRowContext(ctx, `SELECT count(*) FROM source_inventory_scans WHERE updated_at=?`, stamp).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	got, err = candidateProjection(ctx, q.db, 19)
	if err != nil || len(got) != 2 {
		t.Fatal("sibling source changed", got, err)
	}
	// A stale inventory affects the whole source; a pending decision affects only its matching channels.
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=json_insert(source_config,'$.release_channels[#]',json('{"release_channel_key":"second","name":"beta","type":"release"}')) WHERE id=19`)
	if err = q.transaction(ctx, func(tx *sql.Tx) error { return refreshSourceSelections(ctx, tx, 19, stamp) }); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, change, channel, want string
		initialized                 bool
	}{
		{"both-ready", "", "", "2.0", true},
		{"unknown-channel", "", "canary", "", true},
		{"sibling-inventory-stale", `UPDATE tracker_channel_selections SET inventory_revision='obsolete' WHERE tracker_source_id=19 AND channel_key='second'`, "stable", "", true},
		{"unrelated-revision-stale", `UPDATE tracker_channel_selections SET revision='obsolete' WHERE tracker_source_id=19 AND channel_key='second'`, "stable", "2.0", true},
		{"unqualified-needs-all", `UPDATE tracker_channel_selections SET revision='obsolete' WHERE tracker_source_id=19 AND channel_key='second'`, "", "", true},
		{"config-drift", `UPDATE aggregate_tracker_sources SET source_rank=source_rank+1 WHERE id=19`, "stable", "", true},
		{"no-channel-snapshot", `DELETE FROM tracker_channel_selections WHERE tracker_source_id=19`, "stable", "", true},
		{"uninitialized-source", `DELETE FROM tracker_channel_selections WHERE tracker_source_id=19; DELETE FROM source_inventory_scans WHERE tracker_source_id=19`, "stable", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := q.db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if tc.change != "" {
				if _, err = tx.ExecContext(t.Context(), tc.change); err != nil {
					t.Fatal(err)
				}
			}
			p, initialized, err := boundSelection(t.Context(), tx, 19, tc.channel)
			if err != nil || initialized != tc.initialized || str(p["tag_name"]) != tc.want {
				t.Fatalf("initialized=%t, tag=%v, err=%v", initialized, p["tag_name"], err)
			}
		})
	}
}
