package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/worker"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func TestReleasedFetchOutcomes(t *testing.T) {
	root := os.Getenv("RT_FETCH_DB")
	if root == "" {
		t.Skip("requires released FetchTasks.execute outcomes")
	}
	base := filepath.Join(root, "outcomes")
	var cases []struct {
		Label, State, Code, Terminal string
		Result, Status, Stored       fields
		Attempts                     int
		Retryable                    bool
		After                        float64 `json:"retry_after"`
		Inputs                       []struct {
			ID              int64
			Status          int
			After           int `json:"retry_after"`
			Items, Observed []selection.Candidate
		}
	}
	raw, e := os.ReadFile(filepath.Join(base, "cases.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &cases); e != nil || len(cases) != 10 {
		t.Fatal(len(cases), e)
	}
	for _, s := range cases {
		t.Run(s.Label, func(t *testing.T) {
			ctx := t.Context()
			q, e := OpenQueue(ctx, filepath.Join(base, s.Label))
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			var c Claim
			var lease float64
			var previous *string
			if e = q.db.QueryRow(`SELECT id,owner,lease_until,attempts,max_retries,result FROM tasks WHERE kind='fetch' AND state='running' AND target_label='settlement'`).Scan(&c.ID, &c.Owner, &lease, &c.Attempts, &c.MaxRetries, &previous); e != nil {
				t.Fatal(e)
			}
			c.Kind = "fetch"
			q.now = func() time.Time { return time.Unix(int64(lease)-1, 0) }
			if previous != nil {
				c.Result = []byte(*previous)
			}
			h := worker.FetchHandler(q, func(ctx context.Context, c Claim) (worker.FetchOutcome, error) {
				check, e := q.beginFetchCheck(ctx, c)
				if e != nil {
					t.Fatal(e)
				}
				var runs []sourceRun
				var failures []sourceFailure
				for _, input := range s.Inputs {
					r, e := q.beginSourceRun(ctx, c, input.ID)
					if e != nil {
						t.Fatal(e)
					}
					if input.Status == 200 {
						e = q.saveSourceFetch(ctx, &r, sourceFetchResult{Items: input.Items, Observed: input.Observed, Filtered: len(input.Items)})
					} else {
						e = q.failSourceFetch(ctx, r)
						failures = append(failures, sourceFailure{input.ID, "upstream_http_" + strconv.Itoa(input.Status), input.Status != 403, time.Duration(input.After) * time.Second})
					}
					if e != nil {
						t.Fatal(e)
					}
					runs = append(runs, r)
				}
				if s.Label == "first" {
					execQueue(t, q, `CREATE TRIGGER reject_status BEFORE INSERT ON tracker_status BEGIN SELECT raise(ABORT,'test'); END`)
					if _, e := q.completeFetchCheck(ctx, check, runs, failures, false); e == nil {
						t.Fatal("injected status failure committed")
					}
					eqQuery(t, q, "0", `SELECT count(*) FROM tracker_release_history WHERE aggregate_tracker_id=(SELECT id FROM aggregate_trackers WHERE name='settlement')`)
					eqQuery(t, q, "0", `SELECT count(*) FROM tracker_current_releases WHERE aggregate_tracker_id=(SELECT id FROM aggregate_trackers WHERE name='settlement')`)
					execQueue(t, q, `DROP TRIGGER reject_status`)
				}
				out, e := q.completeFetchCheck(ctx, check, runs, failures, false)
				if e != nil {
					t.Fatal(e)
				}
				var got fields
				if e = json.Unmarshal(out.End.Result, &got); e != nil {
					t.Fatal(e)
				}
				if out.End.State != s.State || normalized(out.End.Code) != s.Code || out.Retryable != s.Retryable || out.RetryAfter.Seconds() != s.After || !reflect.DeepEqual(got, s.Result) {
					t.Fatalf("got %s %s %v %v %v want %+v", out.End.State, normalized(out.End.Code), out.Retryable, out.RetryAfter, got, s)
				}
				return out, nil
			})
			if e = h(ctx, c); e != nil {
				t.Fatal(e)
			}
			eqQuery(t, q, s.Terminal, `SELECT state FROM tasks WHERE id=?`, c.ID)
			eqQuery(t, q, strconv.Itoa(s.Attempts), `SELECT attempts FROM tasks WHERE id=?`, c.ID)
			var persisted []byte
			if e = q.db.QueryRow(`SELECT result FROM tasks WHERE id=?`, c.ID).Scan(&persisted); e != nil {
				t.Fatal(e)
			}
			var saved fields
			if e = json.Unmarshal(persisted, &saved); e != nil || !reflect.DeepEqual(saved, s.Stored) {
				t.Fatal("stored result", saved, s.Stored, e)
			}
			var last, code sql.NullString
			var kind string
			var enabled int
			if e = q.db.QueryRow(`SELECT type,enabled,last_version,error FROM tracker_status WHERE name='settlement'`).Scan(&kind, &enabled, &last, &code); e != nil {
				t.Fatal(e)
			}
			if last.String != str(s.Status["last_version"]) || code.String != str(s.Status["error"]) || last.Valid != (s.Status["last_version"] != nil) || kind != s.Status["type"] || float64(enabled) != s.Status["enabled"] {
				t.Fatal(last, code, kind, enabled, s.Status)
			}
		})
	}
}
