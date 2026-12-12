package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
)

func TestSourceHistoryRollbackAndOwnership(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'tracker','now','now');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(10,71,'gh','github','now','now'),(11,71,'other','github','now','now');INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,started_at,status,created_at) VALUES(30,10,'manual','now','running','now')`)
	c := selection.Candidate{Release: discovery.Release{Version: "1", Tag: "v1", Name: "One"}}
	write := func(source int64) error {
		return q.transaction(ctx, func(tx *sql.Tx) error {
			_, e := appendSourceHistory(ctx, tx, source, 30, []selection.Candidate{c}, "2026-01-01T00:00:00")
			return e
		})
	}
	if e := write(11); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("wrong source", e)
	}
	execQueue(t, q, `CREATE TRIGGER fail_late BEFORE INSERT ON source_release_run_observations BEGIN SELECT RAISE(ABORT,'forced failure');END`)
	if e := write(10); e == nil {
		t.Fatal("missing late failure")
	}
	for _, table := range sourceAuditTables {
		var n int
		if e := q.db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); e != nil || n != 0 {
			t.Fatal(table, n, e)
		}
	}
	execQueue(t, q, `DROP TRIGGER fail_late`)
	if e := write(10); e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE source_fetch_runs SET status='success' WHERE id=30`)
	if e := write(10); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("already settled", e)
	}
}

var sourceAuditTables = []string{"source_release_history", "source_release_aliases", "source_release_run_observations", "source_release_alias_run_observations"}

func TestReleasedSourceHistory(t *testing.T) {
	dir := os.Getenv("RT_SOURCE_HISTORY_DB")
	if dir == "" {
		t.Skip("set RT_SOURCE_HISTORY_DB to run source-history readback")
	}
	ctx := t.Context()
	q, e := OpenQueue(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	var steps []struct {
		Name, Stamp string
		Quota       int
		Run, Source int64
		Items       []selection.Candidate
		IDs         map[string]int64
		Tables      map[string][]map[string]any
	}
	b, e := os.ReadFile(filepath.Join(dir, "steps.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(b, &steps); e != nil || len(steps) != 16 {
		t.Fatal(len(steps), e)
	}
	for _, s := range steps {
		if ok := t.Run(s.Name, func(t *testing.T) {
			err := q.transaction(ctx, func(tx *sql.Tx) error {
				if _, err := tx.Exec(`INSERT INTO settings(key,value,updated_at) VALUES('system.release_history_retention_count',?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, s.Quota, s.Stamp); err != nil {
					return err
				}
				ids, err := appendSourceHistory(ctx, tx, s.Source, s.Run, s.Items, s.Stamp)
				if err != nil {
					return err
				}
				if !reflect.DeepEqual(ids, s.IDs) {
					t.Fatalf("IDs %v != %v", ids, s.IDs)
				}
				for _, table := range sourceAuditTables {
					compareAuditTable(t, tx, table, s.Tables[table])
				}
				if auditRows(t, tx, "PRAGMA foreign_key_check") != "[]" {
					t.Fatal("foreign-key violation")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}); !ok {
			break
		}
	}
}

func compareAuditTable(t *testing.T, tx *sql.Tx, table string, want []map[string]any) {
	t.Helper()
	rows, err := tx.Query(`SELECT * FROM ` + table + ` ORDER BY 1,2`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	i := 0
	for rows.Next() {
		if i >= len(want) {
			t.Fatal(table, "unexpected row", i)
		}
		vals := make([]any, len(cols))
		ptr := make([]any, len(cols))
		for j := range vals {
			ptr[j] = &vals[j]
		}
		if err = rows.Scan(ptr...); err != nil {
			t.Fatal(err)
		}
		for j, k := range cols {
			v := vals[j]
			switch n := v.(type) {
			case int64:
				v = float64(n)
			case string:
				if k == "raw_payload" || k == "release_payload" {
					if err = json.Unmarshal([]byte(n), &v); err != nil {
						t.Fatal(err)
					}
				}
			}
			w, ok := want[i][k]
			if !ok || !reflect.DeepEqual(v, w) {
				t.Fatalf("%s row %d %s: got %#v; released %#v", table, i, k, v, w)
			}
		}
		i++
	}
	if err = rows.Err(); err != nil || i != len(want) {
		t.Fatal(table, i, len(want), err)
	}
}
