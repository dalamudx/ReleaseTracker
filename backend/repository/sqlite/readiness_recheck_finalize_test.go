package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestReleasedReadinessRecheckSettlement(t *testing.T) {
	root := os.Getenv("RT_FINALIZE_DIR")
	if root == "" {
		t.Skip("requires readiness-handoff oracle")
	}
	read := func(name string) []byte {
		b, e := os.ReadFile(filepath.Join(root, name))
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	var cases []struct {
		Label, File string
		Finish      int64
		Queries     map[string][]json.RawMessage
		Expected    map[string]fields
	}
	if e := json.Unmarshal(read("recheck-settlements.json"), &cases); e != nil || len(cases) != 3 {
		t.Fatal("missing recheck settlements", e)
	}
	for _, v := range cases {
		t.Run(v.Label, func(t *testing.T) {
			dir := t.TempDir()
			for name, src := range map[string]string{"releases.db": v.File, "system-secrets.json": "system-secrets.json"} {
				if e := os.WriteFile(filepath.Join(dir, name), read(src), 0600); e != nil {
					t.Fatal(e)
				}
			}
			ctx := t.Context()
			q, e := OpenQueue(ctx, dir)
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			q.now = func() time.Time { return time.Unix(v.Finish, 0) }
			project := func(label string) fields {
				t.Helper()
				args := v.Queries[label]
				var query string
				var id int64
				if len(args) != 2 || json.Unmarshal(args[0], &query) != nil || json.Unmarshal(args[1], &id) != nil {
					t.Fatal("invalid comparison")
				}
				var row fields
				e := q.transaction(ctx, func(tx *sql.Tx) error { var err error; row, err = modelRow(ctx, tx, query, id); return err })
				if errors.Is(e, sql.ErrNoRows) {
					return nil
				}
				if e != nil {
					t.Fatal(e)
				}
				for _, k := range []string{"result", "diagnostics", "payload"} {
					if raw, ok := row[k].(string); ok {
						var obj any
						if e := json.Unmarshal([]byte(raw), &obj); e != nil {
							t.Fatal(e)
						}
						row[k] = obj
					}
				}
				b, _ := json.Marshal(row)
				var normalized fields
				json.Unmarshal(b, &normalized)
				return normalized
			}
			before := map[string]fields{}
			for k := range v.Queries {
				before[k] = project(k)
			}
			execQueue(t, q, `CREATE TRIGGER reject_finish BEFORE UPDATE OF finished_at ON deployment_observations BEGIN SELECT RAISE(ABORT,'fixture'); END`)
			if ok, e := q.FinalizeReadiness(ctx); ok || e == nil {
				t.Fatal("accepted incomplete settlement", e)
			}
			for k, want := range before {
				if got := project(k); !reflect.DeepEqual(got, want) {
					t.Fatalf("%s changed after rejected commit", k)
				}
			}
			execQueue(t, q, `DROP TRIGGER reject_finish`)
			if ok, e := q.FinalizeReadiness(ctx); !ok || e != nil {
				t.Fatal(ok, e)
			}
			if ok, e := q.FinalizeReadiness(ctx); ok || e != nil {
				t.Fatal("settled twice", e)
			}
			for k, want := range v.Expected {
				if got := project(k); !reflect.DeepEqual(got, want) {
					t.Errorf("%s got %v want %v", k, got, want)
				}
			}
		})
	}
}
