package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/worker"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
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
		Exchanges                    []struct {
			Method, URL, Body, Delay string
			Status                   int
		}
		Attempts  int
		Retryable bool
		After     float64 `json:"retry_after"`
		Inputs    []int64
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
				n := 0
				cursor := 0
				readHTTP := source.ReleaseReader(discoveryTransport(func(req *http.Request) (*http.Response, error) {
					if cursor >= len(s.Exchanges) {
						t.Fatalf("extra %s %s", req.Method, req.URL.Path)
					}
					x := s.Exchanges[cursor]
					cursor++
					if x.Method != req.Method || x.URL != req.URL.String() {
						t.Fatalf("request %s %s; want %s %s", req.Method, req.URL, x.Method, x.URL)
					}
					header := http.Header{}
					if x.Delay != "" {
						header.Set("Retry-After", x.Delay)
					}
					return &http.Response{StatusCode: x.Status, Header: header, Body: io.NopCloser(strings.NewReader(x.Body))}, nil
				}))
				read := func(ctx context.Context, in uc.Input) (uc.Result, error) {
					if n >= len(s.Inputs) {
						t.Fatal("extra source", in.ID)
					}
					expected := s.Inputs[n]
					n++
					if expected != in.ID || in.Source.Kind != "github" || in.Tracker != "settlement" || in.Source.Repo != "org/"+in.Source.Key {
						t.Fatal("source input", in.ID, in.Source.Key, n)
					}
					return readHTTP(ctx, in)
				}
				out, e := uc.Execute(q, read)(ctx, c)
				if cursor != len(s.Exchanges) {
					t.Fatal("omitted HTTP request", cursor, len(s.Exchanges))
				}
				if n != len(s.Inputs) {
					t.Fatal("omitted source", n)
				}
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
