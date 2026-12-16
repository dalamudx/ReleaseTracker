package sqlite

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/api/route"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
)

func TestExecutorListOwnership(t *testing.T) {
	q, _ := sshOwnerFixture(t)
	p := &Preview{db: q.db}
	check := func(want string) {
		t.Helper()
		result, err := p.Executors(t.Context(), 0, 20, " bOuNd ")
		if err != nil {
			t.Fatal(err)
		}
		items := result["items"].([]fields)
		if result["total"] != int64(1) || len(items) != 1 || items[0]["compose_ownership"] != want {
			t.Fatal(result)
		}
		raw, err := json.Marshal(result)
		if err != nil || strings.Contains(string(raw), "target-only") || strings.Contains(string(raw), "runtime_key") {
			t.Fatal("private runtime material in list", err)
		}
	}
	check("verified")
	execQueue(t, q, `UPDATE ssh_compose_ownership SET runtime_key=NULL`)
	check("verification_required")
	execQueue(t, q, `INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,update_mode,target_ref,created_at,updated_at) SELECT 21,'duplicate',deployment_environment_type,deployment_environment_id,tracker_name,update_mode,target_ref,created_at,updated_at FROM executors WHERE id=20`)
	check("conflict")
	execQueue(t, q, `INSERT INTO executor_snapshots(executor_id,locked,created_at,updated_at) VALUES(20,1,'now','now')`)
	check("recovery_required")
	execQueue(t, q, `UPDATE ssh_compose_ownership SET runtime_key='fixture'`)
	check("recovery_required")
	empty, err := p.Executors(t.Context(), 0, 0, "bound")
	if err != nil || len(empty["items"].([]fields)) != 0 || empty["total"] != int64(1) {
		t.Fatal(empty, err)
	}
	empty, err = p.Executors(t.Context(), 0, 20, "' OR 1=1 --")
	if err != nil || empty["total"] != int64(0) {
		t.Fatal(empty, err)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_run_history`)
}

func TestExecutorListAuthorization(t *testing.T) {
	q, _ := sshOwnerFixture(t)
	token := fixtureApprover(t, q)
	p := &Preview{db: q.db}
	r := route.New(controller.Health{}, identity.Access{Reader: sessionQueries{q.db}, Key: []byte(q.jwtSecret)}, p, p, p, p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	check := func(mode string, want int) {
		t.Helper()
		for _, path := range []string{"/api/executors", "/api/executors/20"} {
			req := httptest.NewRequest("GET", path, nil)
			if mode == "bearer" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			if mode == "cookie" {
				req.Header.Set("Cookie", "releasetracker-access="+token)
			}
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			if res.Code != want {
				t.Fatalf("%s: %d want %d: %s", mode, res.Code, want, res.Body.String())
			}
		}
	}
	check("", 401)
	check("bearer", 200)
	check("cookie", 200)
	execQueue(t, q, `UPDATE settings SET value='78' WHERE key='system.admin_user_id'`)
	check("bearer", 403)
	execQueue(t, q, `DELETE FROM sessions`)
	check("cookie", 401)
}

func TestExecutorListHealthProjection(t *testing.T) {
	for _, c := range []struct {
		name, mode, strategy string
		input                fields
		ready                bool
	}{
		{"defaults", "container", "none", fields{}, true},
		{"legacy-disabled", "container", "none", fields{"grace_period_seconds": 10}, false},
		{"legacy-probe", "container", "runtime_native", fields{"strategy": "runtime_native", "interval_seconds": 5}, true},
		{"default-probe", "container", "auto", fields{"use_default_strategy": true}, true},
		{"helm-default", "helm_release", "helm_status", fields{"use_default_strategy": true}, true},
		{"ssh-default", "ssh_compose", "none", fields{"use_default_strategy": true}, true},
		{"explicit-disabled", "container", "none", fields{"strategy": "runtime_native", "use_default_strategy": true, "readiness_enabled": false, "services": []any{"api"}}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			raw, _ := json.Marshal(c.input)
			got := executorReadHealth(c.input, c.mode)
			if got["strategy"] != c.strategy || got["readiness_enabled"] != c.ready {
				t.Fatal(got)
			}
			after, _ := json.Marshal(c.input)
			if string(raw) != string(after) {
				t.Fatal("mutated stored input")
			}
		})
	}
}
