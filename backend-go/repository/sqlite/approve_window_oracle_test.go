package sqlite

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

func TestReleasedApprovalWindows(t *testing.T) {
	root := os.Getenv("RT_APPROVAL_WINDOWS_DB")
	if root == "" {
		t.Skip("requires released approval window oracle")
	}
	var fixture struct {
		Evidence deployplan.Evidence `json:"evidence"`
		Cases    []struct {
			Label, Fingerprint, Zone string
			Task, Plan               int64
			Now, Due                 float64
			Window                   any
			Expected                 struct {
				State   string
				Expires float64 `json:"expires_at"`
				At      float64 `json:"approved_at"`
				By      string  `json:"approved_by"`
			}
		}
	}
	raw, e := os.ReadFile(filepath.Join(root, "approval-windows.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &fixture); e != nil || len(fixture.Cases) != 7 {
		t.Fatal(len(fixture.Cases), e)
	}
	dir := t.TempDir()
	for _, name := range []string{"releases.db", "system-secrets.json"} {
		raw, e = os.ReadFile(filepath.Join(root, name))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, name), raw, 0600); e != nil {
			t.Fatal(e)
		}
	}
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	token := fixtureApprover(t, q)
	for _, c := range fixture.Cases {
		t.Run(c.Label, func(t *testing.T) {
			q.now = func() time.Time { return time.Unix(int64(c.Now), 0) }
			var window any
			if c.Window != nil {
				raw, e := json.Marshal(c.Window)
				if e != nil {
					t.Fatal(e)
				}
				window = string(raw)
			}
			execQueue(t, q, `UPDATE executors SET maintenance_window=? WHERE id=1`, window)
			execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.timezone',?,'now')`, c.Zone)
			if e = q.ApproveReviewedDeployment(t.Context(), token, c.Task, c.Plan, c.Fingerprint, fixture.Evidence); e != nil {
				t.Fatal(e)
			}
			var state, by string
			var expires, at, due float64
			var pending, attempts int
			e = q.db.QueryRow(`SELECT p.state,p.approved_by,p.approved_at,p.expires_at,t.due_at,t.approval_pending,t.attempts FROM deployment_plans p JOIN tasks t ON t.id=p.task_id WHERE p.id=?`, c.Plan).Scan(&state, &by, &at, &expires, &due, &pending, &attempts)
			if e != nil {
				t.Fatal(e)
			}
			if state != c.Expected.State || by != c.Expected.By || at != c.Expected.At || expires != c.Expected.Expires || due != c.Due || pending != 0 || attempts != 0 {
				t.Fatalf("approval mismatch: %s %s %.0f %.0f %.0f %d %d; want %+v due %.0f", state, by, at, expires, due, pending, attempts, c.Expected, c.Due)
			}
		})
	}
}
