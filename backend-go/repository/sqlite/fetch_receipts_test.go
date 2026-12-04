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
	for _, name := range []string{"hook-active", "hook-disabled", "hook-deleted", "pair-deleted"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			q, e := OpenQueue(ctx, filepath.Join(base, name))
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			var c Claim
			var stamp float64
			tracker := "hook-check"
			if name == "pair-deleted" {
				tracker = "two-hooks"
			}
			if e = q.db.QueryRow(`SELECT id,owner,updated_at FROM tasks WHERE kind='fetch' AND target_label=? AND state='running'`, tracker).Scan(&c.ID, &c.Owner, &stamp); e != nil {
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
			if name == "pair-deleted" {
				ok, e := q.Finish(ctx, c, *d)
				if e != nil || !ok {
					t.Fatal(ok, e)
				}
				if id, e := q.DispatchWebhookFetch(ctx, q.now()); id != 0 || e != nil {
					t.Fatal(id, e)
				}
				eqQuery(t, q, "1", `SELECT count(*) FROM source_refresh_requests WHERE task_id=? AND state='ignored' AND reason='configuration_changed'`, c.ID)
				eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE target_label='two-hooks'`)
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM source_fetch_runs`)
			eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
		})
	}
}
