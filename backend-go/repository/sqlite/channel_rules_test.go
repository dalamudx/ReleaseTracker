package sqlite

import (
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"strings"
	"testing"
)

func TestInvalidLegacyRuleFencesOnlyItsChannel(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	const cfg = `{"release_channels":[{"release_channel_key":" a ","name":"stable"},{"release_channel_key":"b","name":"beta"}]}`
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(74,'rules','2000','2000')`)
	execQueue(t, q, `INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(20,74,'registry','container',?,'2000','2000')`, cfg)
	observe := func(tag string) {
		t.Helper()
		stamp := "2025-01-0" + tag[:1] + "T00:00:00"
		err := q.transaction(ctx, func(tx *sql.Tx) error {
			item := selection.Candidate{Release: discovery.Release{Tag: tag, Name: tag, Version: tag}, Tracker: "rules", Digest: point("sha256:" + strings.Repeat(string(tag[0]), 64))}
			if e := saveCandidates(ctx, tx, 20, "container", []string{tag}, []selection.Candidate{item}, stamp); e != nil {
				return e
			}
			return refreshSourceSelections(ctx, tx, 20, stamp)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	target := func(channel, want string) {
		t.Helper()
		tx, e := q.db.BeginTx(ctx, nil)
		if e != nil {
			t.Fatal(e)
		}
		defer tx.Rollback()
		m, initialized, e := boundSelection(ctx, tx, 20, channel)
		if e != nil || !initialized || str(m["version"]) != want {
			t.Fatalf("channel %s: initialized=%v got %v err %v", channel, initialized, m, e)
		}
	}
	observe("2.00")
	target("stable", "2.00")
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.release_channels[0].exclude_pattern','[') WHERE id=20`)
	// 1.1.19 can sign ready rows for the invalid config, so a config-hash mismatch alone is not a defense.
	var raw string
	var rank int64
	if e := q.db.QueryRowContext(ctx, `SELECT source_config,source_rank FROM aggregate_tracker_sources WHERE id=20`).Scan(&raw, &rank); e != nil {
		t.Fatal(e)
	}
	hash, e := sourceHash(20, 74, rank, "registry", "container", true, nil, raw)
	if e != nil {
		t.Fatal(e)
	}
	for _, key := range []string{"a", "b"} {
		var payload string
		if e = q.db.QueryRowContext(ctx, `SELECT release_payload FROM tracker_channel_selections WHERE tracker_source_id=20 AND channel_key=?`, key).Scan(&payload); e != nil {
			t.Fatal(e)
		}
		var m fields
		if e = json.Unmarshal([]byte(payload), &m); e != nil {
			t.Fatal(e)
		}
		rev, e := selection.Revision(hash, key, "ready", m)
		if e != nil {
			t.Fatal(e)
		}
		execQueue(t, q, `UPDATE tracker_channel_selections SET revision=?,config_hash=? WHERE tracker_source_id=20 AND channel_key=?`, rev, hash, key)
	}
	check := func(healthy string) {
		t.Helper()
		target("stable", "")
		target("beta", healthy)
		target("", "")
		p := Preview{db: q.db}
		rows, e := p.readSelections(ctx, 74)
		if e != nil || len(rows) != 2 || rows[0].State != "pending" || rows[0].Reason == nil || *rows[0].Reason != "invalid_exclude_pattern" || rows[0].Payload["version"] != "2.00" || rows[1].State != "ready" {
			t.Fatalf("snapshots=%+v error=%v", rows, e)
		}
		view, e := p.Current(ctx, "rules", nil)
		if e != nil || view["latest_release"].(fields)["version"] != healthy {
			t.Fatal(view, e)
		}
	}
	check("2.00")
	eqQuery(t, q, "ready", `SELECT state FROM tracker_channel_selections WHERE tracker_source_id=20 AND channel_key='a'`)
	observe("3.0")
	check("3.0")
	eqQuery(t, q, raw, `SELECT source_config FROM aggregate_tracker_sources WHERE id=20`)
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=? WHERE id=20`, cfg)
	observe("3.0")
	target("stable", "3.0")
	target("beta", "3.0")
	execQueue(t, q, `DELETE FROM tracker_channel_selections WHERE tracker_source_id=20;DELETE FROM source_inventory_scans WHERE tracker_source_id=20`)
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=? WHERE id=20`, raw)
	target("stable", "")
	p := Preview{db: q.db}
	view, e := p.Current(ctx, "rules", nil)
	if e != nil {
		t.Fatal(e)
	}
	status := view["channel_selections"].([]fields)
	if len(status) != 1 || status[0]["channel_key"] != "a" || status[0]["state"] != "pending" || status[0]["revision"] != nil {
		t.Fatal(status)
	}
}
