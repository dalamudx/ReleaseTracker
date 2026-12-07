package sqlite

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
)

func TestReleasedManualWindows(t *testing.T) {
	root := os.Getenv("RT_MANUAL_WINDOWS_DB")
	if root == "" {
		t.Skip("requires manual-windows oracle")
	}
	dir := t.TempDir()
	for src, dst := range map[string]string{"manual-window-base.db": "releases.db", "system-secrets.json": "system-secrets.json"} {
		b, e := os.ReadFile(filepath.Join(root, src))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, dst), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	raw, e := os.ReadFile(filepath.Join(root, "manual-windows.json"))
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Mode, Identity, State string
		Window                *string
		Config, Payload       fields
		Task                  int64
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e = d.Decode(&cases); e != nil || len(cases) != 7 {
		t.Fatal("invalid manual windows oracle", e)
	}
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	token := fixtureApprover(t, q)
	for index, c := range cases {
		execQueue(t, q, `UPDATE executors SET update_mode=?,maintenance_window=? WHERE id=1`, c.Mode, c.Window)
		e = q.transaction(t.Context(), func(tx *sql.Tx) error {
			s, e := readExecutorSnapshot(t.Context(), tx, 1, true, false)
			if e != nil {
				return e
			}
			if s.Identity != c.Identity || !sameBindingJSON(s.Executor, c.Config) {
				t.Fatal("manual window configuration differs", c.Mode)
			}
			if c.Mode == "maintenance_window" {
				automatic, err := storedDeploymentSnapshot(t.Context(), tx, 1)
				if err != nil {
					return err
				}
				if automatic.Identity != c.Identity || !sameBindingJSON(automatic.Executor, c.Config) {
					t.Fatal("automatic window configuration differs", c.Mode)
				}
			}
			return nil
		})
		if e != nil {
			t.Fatal(c.Mode, e)
		}
		if index == 0 && os.Getenv("RT_EXECUTOR_UI") == "1" {
			if e = os.WriteFile(filepath.Join(root, "access"), []byte(token), 0600); e != nil {
				t.Fatal(e)
			}
			router, _ := managementSPARouter(q)
			controller.RegisterExecutorRuns(router, q)
			runManagementSPA(t, root, router, "manual")
			eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, c.Task)
		}
		receipt, e := q.RunExecutor(t.Context(), token, 1)
		if e != nil || receipt.ID != c.Task || receipt.State != c.State {
			t.Fatal(c.Mode, receipt, e)
		}
		var payload string
		if e = q.db.QueryRow(`SELECT payload FROM tasks WHERE id=?`, receipt.ID).Scan(&payload); e != nil {
			t.Fatal(e)
		}
		got, e := materialJSON(&payload)
		if e != nil || !sameBindingJSON(got, c.Payload) {
			t.Fatal("manual window payload differs", c.Mode, e)
		}
	}
}
