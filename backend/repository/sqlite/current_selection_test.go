package sqlite

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestCurrentSelectionReadMatchesRelease(t *testing.T) {
	b, err := os.ReadFile("../../../compat/currentview/release.json")
	if err != nil {
		t.Fatal(err)
	}
	var sample struct {
		Ready struct {
			Proof struct {
				Config   string `json:"config_hash"`
				Revision string
				Target   json.RawMessage
			}
		}
	}
	if err = json.Unmarshal(b, &sample); err != nil {
		t.Fatal(err)
	}
	proof := sample.Ready.Proof
	for _, tc := range []struct{ name, change, state string }{{"ready", "", "ready"}, {"revision", `UPDATE tracker_channel_selections SET revision='obsolete'`, "pending"}, {"config", `UPDATE aggregate_tracker_sources SET credential_name='changed'`, "pending"}, {"inventory", `UPDATE source_inventory_scans SET updated_at='new'`, "pending"}, {"missing", `DELETE FROM source_inventory_scans`, "pending"}} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _ := fixture(t)
			db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := db.Exec(q, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec(`INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(1,'current-oracle','2000-01-01','2000-01-01');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(1,1,'镜像🚀<&>','container','{"image":"nginx","registry":"registry.invalid","version_format":"retired","release_channels":[{"release_channel_key":"stable","name":"stable","type":"release"}]}','2000-01-01','2000-01-01');INSERT INTO source_inventory_scans(tracker_source_id,origin,updated_at) VALUES(1,'live','first')`)
			exec(`INSERT INTO tracker_channel_selections(aggregate_tracker_id,tracker_source_id,channel_key,channel_name,inventory_revision,state,config_hash,revision,release_payload,updated_at) VALUES(1,1,'stable','stable','first','ready',?,?,?,'2000-01-02')`, proof.Config, proof.Revision, string(proof.Target))
			if tc.change != "" {
				exec(tc.change)
			}
			if err = db.Close(); err != nil {
				t.Fatal(err)
			}
			p, err := OpenPreview(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			rows, err := p.readSelections(t.Context(), 1)
			if err != nil || len(rows) != 1 {
				t.Fatal("missing snapshot", err)
			}
			r := rows[0]
			wantRevision := proof.Revision
			if tc.name == "revision" {
				wantRevision = "obsolete"
			}
			if r.State != tc.state || r.Payload["version"] != "1.2.3" || r.Revision != wantRevision {
				t.Fatal("display/selection mismatch")
			}
			if tc.state == "pending" && (r.Reason == nil || *r.Reason != "awaiting_check") {
				t.Fatal("lost stale evidence")
			}
		})
	}
}
