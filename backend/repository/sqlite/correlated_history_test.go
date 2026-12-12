package sqlite

import (
	"database/sql"
	"testing"
)

func TestCorrelatedHistoryRequiresLocalEvidence(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'one','now','now'),(72,'other','now','now');
 INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(10,71,'git','github','now','now');
 INSERT INTO source_release_observations(id,tracker_source_id,source_release_key,name,tag_name,version,url,observed_at,created_at,updated_at) VALUES(31,10,'v1','one','v1','1','','now','now','now');
 INSERT INTO canonical_releases(id,aggregate_tracker_id,canonical_key,version,name,tag_name,url,created_at,updated_at) VALUES(21,71,'1','1','one','v1','','now','now');
 INSERT INTO canonical_release_observations VALUES(21,31,'primary','now')`)
	read := func() error {
		return q.transaction(ctx, func(tx *sql.Tx) error {
			items, e := correlatedHistoryCandidates(ctx, tx, 71)
			if len(items) != 0 {
				t.Fatal("missing source history is not usable evidence", items)
			}
			return e
		})
	}
	if err := read(); err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET aggregate_tracker_id=72 WHERE id=10`)
	if err := read(); err == nil {
		t.Fatal("accepted observation belonging to another tracker")
	}
}
