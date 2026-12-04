package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fetchContextCurrent(ctx context.Context, tx *sql.Tx, raw []byte) (bool, error) {
	p, e := decodeFetch(raw)
	if e != nil {
		return false, e
	}
	return p.current(ctx, tx)
}
func TestReleasedFetchIngress(t *testing.T) {
	root := os.Getenv("RT_FETCH_DB")
	if root == "" {
		t.Skip("requires the released fetch ingress oracle")
	}
	ctx := t.Context()
	q, err := OpenQueue(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	raw, err := os.ReadFile(filepath.Join(root, "steps.json"))
	if err != nil {
		t.Fatal(err)
	}
	var oracle struct {
		Triggers int
		Steps    []struct {
			Label, Mode, Error string
			Sources            []int64
			Args               struct {
				Requests []int64  `json:"request_ids"`
				Aliases  []string `json:"priority_aliases"`
				Key      *string  `json:"trigger_key"`
				Attempts int      `json:"initial_attempts"`
				Retries  *int     `json:"max_retries"`
			}
			Task struct {
				ID       int64
				Payload  string
				Resource string `json:"resource_key"`
				Dedupe   string `json:"dedupe_key"`
				Attempts int
				Retries  int `json:"max_retries"`
			}
		}
	}
	if err = json.Unmarshal(raw, &oracle); err != nil || len(oracle.Steps) != 11 {
		t.Fatal(err)
	}
	var claimed []byte
	for _, s := range oracle.Steps {
		t.Run(s.Label, func(t *testing.T) {
			if s.Label == "manual-running" {
				c, e := q.Claim(ctx, "fetch", time.Minute, 1)
				if e != nil || c == nil || c.ID != 1 {
					t.Fatal(c, e)
				}
				claimed = c.Payload
			}
			if s.Label == "after-edit" {
				execQueue(t, q, `UPDATE aggregate_trackers SET description='after' WHERE name='多源'`)
			}
			id, e := q.EnqueueFetch(ctx, FetchRequest{Tracker: "多源", Mode: s.Mode, SourceIDs: s.Sources, RequestIDs: s.Args.Requests, PriorityAliases: s.Args.Aliases, TriggerKey: s.Args.Key, InitialAttempts: s.Args.Attempts, MaxRetries: s.Args.Retries}, q.now())
			if s.Error != "" {
				if id != 0 || e == nil || e.Error() != s.Error {
					t.Fatal(id, e, s.Error)
				}
				return
			}
			if e != nil || id != s.Task.ID {
				t.Fatal(id, e, s.Task.ID)
			}
			var payload, resource, dedupe string
			var attempts, retries int
			if e = q.db.QueryRow(`SELECT payload,resource_key,dedupe_key,attempts,max_retries FROM tasks WHERE id=?`, id).Scan(&payload, &resource, &dedupe, &attempts, &retries); e != nil {
				t.Fatal(e)
			}
			if payload != s.Task.Payload || resource != s.Task.Resource || dedupe != s.Task.Dedupe || attempts != s.Task.Attempts || retries != s.Task.Retries {
				t.Fatalf("got %s %s %s %d %d want %+v", payload, resource, dedupe, attempts, retries, s.Task)
			}
			if e = q.transaction(ctx, func(tx *sql.Tx) error {
				ok, e := fetchContextCurrent(ctx, tx, []byte(payload))
				if e != nil || !ok {
					t.Fatal("new context", ok, e)
				}
				if claimed != nil {
					ok, e = fetchContextCurrent(ctx, tx, claimed)
					if e != nil || ok != (s.Label != "after-edit") {
						t.Fatal("prior context", ok, e)
					}
				}
				return nil
			}); e != nil {
				t.Fatal(e)
			}
		})
	}
	eqQuery(t, q, fmt.Sprint(oracle.Triggers), `SELECT count(*) FROM task_triggers`)
	eqQuery(t, q, "0", `SELECT count(*) FROM source_fetch_runs`)
}
