package sqlite

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/backup"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/ruletemplates"
	"github.com/gin-gonic/gin"
)

func TestRuleTemplatesAPI(t *testing.T) {
	q, _ := newTestQueue(t)
	admin := fixtureApprover(t, q)
	viewer := "Bearer " + fixtureNonAdminToken(t, q)
	r := gin.New()
	controller.RegisterRuleTemplates(r, q, identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey})
	call := fixtureJSONCaller(t, r)
	const path = "/api/rule-templates"
	for _, route := range [][2]string{{"GET", ""}, {"POST", ""}, {"PUT", "/1"}, {"DELETE", "/1"}, {"POST", "/test"}} {
		method, url := route[0], path+route[1]
		for token, want := range map[string]int{"": 401, viewer: 403} {
			if rec := call(method, url, token, nil); rec.Code != want {
				t.Fatalf("%s %s: got %d, want %d", method, url, rec.Code, want)
			}
		}
		if method != "GET" {
			req := httptest.NewRequest(method, url, nil)
			req.AddCookie(&http.Cookie{Name: "releasetracker-access", Value: admin})
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != 403 {
				t.Fatalf("%s %s without CSRF: %d", method, url, rec.Code)
			}
		}
	}
	check := func(method, suffix string, body any, status int, want any) {
		t.Helper()
		rec := call(method, path+suffix, "Bearer "+admin, body)
		if rec.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, suffix, rec.Code, status, rec.Body)
		}
		assertStageJSON(t, method+" "+suffix, json.RawMessage(rec.Body.Bytes()), want)
	}
	blank := fields{"include_pattern": "", "exclude_pattern": "", "samples": []string{}}
	check("POST", "/test", blank, 200, fields{"results": []any{}})
	check("POST", "/test", fields{"include_pattern": nil, "exclude_pattern": "", "samples": []string{}}, 422, fields{"code": "invalid_rule_template"})
	check("POST", "/test", fields{"include_pattern": "", "exclude_pattern": "", "samples": []string{"beta"}, "id": 1}, 422, fields{"detail": "Invalid request body"})
	blank["samples"] = []string{"latest"}
	check("POST", "/test", blank, 200, fields{"results": []fields{{"tag": "latest", "matched": true}}})
	rule := fields{"include_pattern": `v(?<version>\d+)-r(?P<revision>\d+)`, "exclude_pattern": `-r0$`, "samples": []string{"v12-r3", "v12-r0", "other", "xv12-r3", "v12-r3"}}
	check("POST", "/test", rule, 200, fields{"results": []fields{
		{"tag": "v12-r3", "matched": true, "version": "12", "revision": "3"},
		{"tag": "v12-r0", "matched": false, "reason": "excluded"},
		{"tag": "other", "matched": false, "reason": "not_included"},
		{"tag": "xv12-r3", "matched": true},
		{"tag": "v12-r3", "matched": true, "version": "12", "revision": "3"},
	}})
	for _, key := range []string{"include_pattern", "exclude_pattern"} {
		bad := fields{"include_pattern": "", "exclude_pattern": "", "samples": []string{}, key: `(`}
		check("POST", "/test", bad, 422, fields{"code": "invalid_" + key})
	}
	for _, samples := range []any{nil, []any{nil}, make([]string, 101), []string{strings.Repeat("a", 257)}} {
		bad := maps.Clone(rule)
		bad["samples"] = samples
		check("POST", "/test", bad, 422, fields{"code": "invalid_samples"})
	}
	check("POST", "", rule, 422, fields{"detail": "Invalid request body"})
	rule = fields{"name": "Empty", "description": "", "pattern": "", "samples": []string{"v1", "rc"}}
	check("POST", "", rule, 422, fields{"code": "pattern_required"})
	rule["pattern"] = "("
	check("POST", "", rule, 422, fields{"code": "invalid_pattern"})
	rule["pattern"] = `^v\d+`
	check("POST", "", fields{"name": strings.Repeat("a", 32769)}, 413, fields{"detail": "Request body too large"})
	rule["name"], rule["description"] = "  ", "Sample"
	check("POST", "", rule, 422, fields{"code": "name_required"})
	rule["name"] = strings.Repeat("a", 81)
	check("POST", "", rule, 422, fields{"code": "name_too_long"})
	check("GET", "", nil, 200, fields{"items": []any{}})
	rule["name"] = "  Stable  "
	saved := maps.Clone(rule)
	saved["name"], saved["id"] = "Stable", 1
	check("POST", "", rule, 201, saved)
	check("GET", "", nil, 200, fields{"items": []fields{saved}})
	check("POST", "", rule, 409, fields{"code": "rule_template_name_exists"})
	other := fields{"name": "Other", "description": "", "pattern": "beta", "samples": []string{}}
	second := maps.Clone(other)
	second["id"] = 2
	check("POST", "", other, 201, second)
	check("PUT", "/2", rule, 409, fields{"code": "rule_template_name_exists"})
	check("PUT", "/0", rule, 422, fields{"code": "invalid_template_id"})
	check("DELETE", "/1", nil, 200, fields{"deleted": true})
	check("DELETE", "/1", nil, 404, fields{"code": "rule_template_not_found"})
	check("PUT", "/1", rule, 404, fields{"code": "rule_template_not_found"})
	saved["id"] = 2
	check("PUT", "/2", rule, 200, saved)
	check("GET", "", nil, 200, fields{"items": []fields{saved}})
}

func TestRuleTemplateBackupRestore(t *testing.T) {
	for _, schema := range []string{"current", "paired", "before-templates"} {
		compatibility := backup.Current
		if schema != "current" {
			compatibility = backup.Upgrade
		}
		t.Run(schema, func(t *testing.T) {
			ctx := t.Context()
			q, _ := newTestQueue(t)
			want := []ruletemplates.Template{}
			if schema != "current" {
				requireDBMate(t)
				_, downType := parseDbmateSections(t, "../../dbmate/migrations/20261025000001_deployment_environment_type.sql")
				execQueue(t, q, downType)
				execQueue(t, q, `DELETE FROM schema_migrations WHERE version IN ('20261026000001','20261025000001')`)
				_, revert := parseDbmateSections(t, "../../dbmate/migrations/20261024000001_deployment_environments.sql")
				execQueue(t, q, revert)
				execQueue(t, q, `DELETE FROM schema_migrations WHERE version='20261024000001'`)
				_, down := parseDbmateSections(t, "../../dbmate/migrations/20261023000001_single_regex_templates.sql")
				execQueue(t, q, down)
				execQueue(t, q, `DELETE FROM schema_migrations WHERE version='20261023000001'`)
			}
			if schema == "before-templates" {
				_, down := parseDbmateSections(t, "../../dbmate/migrations/20261022000001_rule_templates.sql")
				execQueue(t, q, down)
				if err := checkBaseline(ctx, q.db); !errors.Is(err, errSchema) {
					t.Fatalf("missing table accepted for current ledger: %v", err)
				}
				execQueue(t, q, `DELETE FROM schema_migrations WHERE version='20261022000001'`)
				var legacy bool
				if err := checkSchema(ctx, q.db, &legacy); err != nil || legacy {
					t.Fatalf("previous run-now schema: legacy=%t, err=%v", legacy, err)
				}
			} else if schema == "paired" {
				execQueue(t, q, `INSERT INTO rule_templates(name,description,include_pattern,exclude_pattern,samples) VALUES
				('A','note','v','rc','["v1"]'),('A #1','',' ','beta','[]'),('B','','x','x','[]'),('C','','y','','[]')`)
				want = []ruletemplates.Template{
					{ID: 1, Name: "A", Description: "note", Pattern: "v", Samples: []string{"v1"}},
					{ID: 2, Name: "A #1", Pattern: "beta", Samples: []string{}},
					{ID: 5, Name: "A #1-2", Description: "note", Pattern: "rc", Samples: []string{"v1"}},
					{ID: 3, Name: "B", Pattern: "x", Samples: []string{}},
					{ID: 4, Name: "C", Pattern: "y", Samples: []string{}},
				}
			} else {
				item, err := q.SaveRuleTemplate(ctx, ruletemplates.Template{Name: "Stable", Description: "Test", Pattern: `^v\d+`, Samples: []string{"v2", "v2rc"}})
				if err != nil {
					t.Fatal(err)
				}
				want = append(want, item)
			}
			archive, err := NewInstanceBackup(q, InstanceBackupOptions{}).Create(ctx, nil, false)
			if err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(t.TempDir(), "restored")
			m, err := RestoreToNewDirectory(ctx, archive, dest, time.Now())
			if err != nil || m.Info().Compatibility != compatibility {
				t.Fatalf("restore: %v, %+v", err, m.Info())
			}
			restored, err := OpenQueue(ctx, dest)
			if err != nil {
				t.Fatal(err)
			}
			defer restored.Close()
			items, err := restored.ListRuleTemplates(ctx)
			if err != nil {
				t.Fatal(err)
			}
			assertStageJSON(t, "restored templates", items, want)
		})
	}
}
