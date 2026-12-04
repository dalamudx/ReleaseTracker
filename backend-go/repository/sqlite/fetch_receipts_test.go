package sqlite

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReleasedFetchReceipts(t *testing.T) {
	base := os.Getenv("RT_FETCH_DB")
	if base == "" {
		t.Skip("requires released receipt snapshots")
	}
	for _, name := range []string{"hook-active", "hook-disabled", "hook-deleted"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			q, e := OpenQueue(ctx, filepath.Join(base, name))
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			var c Claim
			var stamp float64
			if e = q.db.QueryRow(`SELECT id,owner,updated_at FROM tasks WHERE kind='fetch' AND target_label='hook-check' AND state='running'`).Scan(&c.ID, &c.Owner, &stamp); e != nil {
				t.Fatal(e)
			}
			q.now = func() time.Time { return time.Unix(int64(stamp), 0).Add(time.Second) }
			d, e := q.PrepareFetch(ctx, c)
			if e != nil {
				t.Fatal(e)
			}
			if name == "hook-active" {
				if d != nil {
					t.Fatal(d)
				}
			} else if d == nil || d.State != "superseded" || d.Code == nil || *d.Code != "configuration_changed" {
				t.Fatal(d)
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM source_fetch_runs`)
			eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
		})
	}
}
