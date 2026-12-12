package sqlite

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestReleasedFetchReceipts(t *testing.T) {
	base := os.Getenv("RT_FETCH_DB")
	if base == "" {
		t.Skip("requires released receipt snapshots")
	}
	for _, name := range []string{"hook-active", "hook-disabled", "hook-deleted", "pair-active", "pair-disabled", "pair-deleted"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			q, e := OpenQueue(ctx, filepath.Join(base, name))
			if e != nil {
				t.Fatal(e)
			}
			defer func() { q.Close() }()
			var c Claim
			var stamp float64
			tracker := "hook-check"
			if name == "pair-active" || name == "pair-deleted" || name == "pair-disabled" {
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
			if name == "pair-active" {
				if d != nil {
					t.Fatal(d)
				}
				var a, b int64
				if e = q.db.QueryRow(`SELECT min(id),max(id) FROM aggregate_tracker_sources WHERE aggregate_tracker_id=(SELECT id FROM aggregate_trackers WHERE name='two-hooks')`).Scan(&a, &b); e != nil {
					t.Fatal(e)
				}
				// Both orderings use the same admitted snapshot and the same administrator action.
				revoke := func(v *Queue) { execQueue(t, v, `DELETE FROM repository_webhooks WHERE tracker_source_id=?`, a) }
				v, e := OpenQueue(ctx, cloneFetchSnapshot(t, q, filepath.Join(base, name)))
				if e != nil {
					t.Fatal(e)
				}
				defer v.Close()
				v.now = q.now
				revoke(v)
				if n, e := v.StartAttempt(ctx, c); n != 0 || !errors.Is(e, errFetchChanged) {
					t.Fatal(n, e)
				}
				if n, e := q.StartAttempt(ctx, c); n != 1 || e != nil {
					t.Fatal(n, e)
				}
				ra, e := q.beginSourceRun(ctx, c, a)
				if e != nil {
					t.Fatal(e)
				}
				revoke(q)
				if e = q.saveSourceFetch(ctx, &ra, sourceFetchResult{}); e != nil {
					t.Fatal(e)
				}
				rb, e := q.beginSourceRun(ctx, c, b)
				if e != nil {
					t.Fatal(e)
				}
				if e = q.failSourceFetch(ctx, rb); e != nil {
					t.Fatal(e)
				}
				if ok, e := q.publishFetch(ctx, c, []sourceRun{ra, rb}); e != nil || ok {
					t.Fatal("partial check published", ok, e)
				}
				execQueue(t, q, `UPDATE aggregate_tracker_sources SET enabled=0 WHERE id=?`, a)
				if ok, e := q.publishFetch(ctx, c, []sourceRun{ra, rb}); !errors.Is(e, errFetchChanged) || ok {
					t.Fatal(ok, e)
				}
				code := "configuration_changed"
				if ok, e := q.Finish(ctx, c, Completion{State: "superseded", Code: &code}); !ok || e != nil {
					t.Fatal(ok, e)
				}
				if id, e := q.DispatchWebhookFetch(ctx, q.now()); id != 0 || e != nil {
					t.Fatal(id, e)
				}
				eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE target_label='two-hooks'`)
				return
			}
			if name == "hook-active" {
				if d != nil {
					t.Fatal(d)
				}
			} else if d == nil || d.State != "superseded" || d.Code == nil || *d.Code != "configuration_changed" {
				t.Fatal(d)
			}
			if name == "pair-deleted" || name == "pair-disabled" {
				var receipt, b int64
				if e = q.db.QueryRow(`SELECT id,tracker_source_id FROM source_refresh_requests WHERE task_id=? AND tracker_source_id IN (SELECT id FROM aggregate_tracker_sources WHERE source_key='b')`, c.ID).Scan(&receipt, &b); e != nil {
					t.Fatal(e)
				}
				if name == "pair-deleted" {
					for _, which := range []string{"disabled", "generation", "identity", "receipt"} {
						t.Run(which, func(t *testing.T) {
							tmp := t.TempDir()
							execQueue(t, q, `VACUUM INTO ?`, filepath.Join(tmp, "releases.db"))
							key, e := os.ReadFile(filepath.Join(base, name, "system-secrets.json"))
							if e != nil {
								t.Fatal(e)
							}
							if e = os.WriteFile(filepath.Join(tmp, "system-secrets.json"), key, 0600); e != nil {
								t.Fatal(e)
							}
							v, e := OpenQueue(ctx, tmp)
							if e != nil {
								t.Fatal(e)
							}
							defer v.Close()
							v.now = q.now
							switch which {
							case "disabled":
								execQueue(t, v, `UPDATE aggregate_tracker_sources SET enabled=0 WHERE id=?`, b)
							case "generation":
								execQueue(t, v, `UPDATE repository_webhooks SET generation=generation+1 WHERE tracker_source_id=?`, b)
							case "identity":
								execQueue(t, v, `UPDATE aggregate_tracker_sources SET source_config='{"repo":"different/repo"}' WHERE id=?`, b)
							case "receipt":
								execQueue(t, v, `UPDATE source_refresh_requests SET state='ignored' WHERE id=?`, receipt)
							}
							if ok, e := v.Finish(ctx, c, *d); e != nil || !ok {
								t.Fatal(ok, e)
							}
							if id, e := v.DispatchWebhookFetch(ctx, v.now()); e != nil || id != 0 {
								t.Fatal(id, e)
							}
							eqQuery(t, v, "1", `SELECT count(*) FROM tasks WHERE target_label='two-hooks'`)
						})
					}
				}
				// Even a successful earlier preview would not authorize starting with a revoked receipt.
				if n, e := q.StartAttempt(ctx, c); n != 0 || !errors.Is(e, errFetchChanged) {
					t.Fatal(n, e)
				}
				eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, c.ID)
				eqQuery(t, q, "0", `SELECT count(*) FROM task_attempts WHERE task_id=?`, c.ID)
				// A failed replacement must not settle the old task or lose the surviving receipt.
				execQueue(t, q, `CREATE TRIGGER break_relink BEFORE UPDATE OF task_id ON source_refresh_requests BEGIN SELECT raise(ABORT,'test'); END`)
				if ok, e := q.Finish(ctx, c, *d); ok || e == nil {
					t.Fatal(ok, e)
				}
				eqQuery(t, q, "running", `SELECT state FROM tasks WHERE id=?`, c.ID)
				eqQuery(t, q, "1", `SELECT count(*) FROM source_refresh_requests WHERE task_id=? AND id=?`, c.ID, receipt)
				execQueue(t, q, `DROP TRIGGER break_relink`)
				ok, e := q.Finish(ctx, c, *d)
				if e != nil || !ok {
					t.Fatal(ok, e)
				}
				if ok, e = q.Finish(ctx, c, *d); e != nil || ok {
					t.Fatal(ok, e)
				}
				clock := q.now
				q.Close()
				q, e = OpenQueue(ctx, filepath.Join(base, name))
				if e != nil {
					t.Fatal(e)
				}
				q.now = clock
				for range 2 {
					if id, e := q.DispatchWebhookFetch(ctx, q.now()); e != nil || id != 0 {
						t.Fatal(id, e)
					}
				}
				var replacement int64
				if e = q.db.QueryRow(`SELECT task_id FROM source_refresh_requests WHERE id=?`, receipt).Scan(&replacement); e != nil || replacement == c.ID {
					t.Fatal(replacement, e)
				}
				eqQuery(t, q, "superseded:configuration_changed", `SELECT state||':'||error_code FROM tasks WHERE id=?`, c.ID)
				eqQuery(t, q, "2", `SELECT count(*) FROM tasks WHERE target_label='two-hooks'`)
				if name == "pair-disabled" {
					eqQuery(t, q, "1", `SELECT count(*) FROM source_refresh_requests WHERE task_id=? AND state='ignored' AND reason='configuration_changed'`, c.ID)
				}
				eqQuery(t, q, "webhook-requests:"+strconv.FormatInt(receipt, 10), `SELECT trigger_key FROM task_triggers WHERE task_id=?`, replacement)
				fresh := take(t, q, "fetch", 1, replacement)
				p, e := decodeFetch(fresh.Payload)
				if e != nil || !slices.Equal(p.Sources, []int64{b}) || !slices.Equal(p.Requests, []int64{receipt}) {
					t.Fatal(p, e)
				}
				if d, e = q.PrepareFetch(ctx, *fresh); d != nil || e != nil {
					t.Fatal(d, e)
				}
				if name == "pair-deleted" {
					exerciseReplacementFetch(t, q, *fresh, b)
					eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
					return
				}
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM source_fetch_runs`)
			eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
		})
	}
}
