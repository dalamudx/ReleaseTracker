package sqlite

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/webhook"
	"github.com/gin-gonic/gin"
)

func TestManagementWebhookHTTP(t *testing.T) {
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'fixture','now','now'),(72,'other','now','now');
		INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,enabled,created_at,updated_at) VALUES
		(10,71,'git','github','{"repo":"org/repo"}',1,'now','now'),(11,71,'image','container','{}',1,'now','now'),
		(12,71,'chart','helm','{}',1,'now','now'),(13,71,'disabled','container','{}',0,'now','now'),
		(14,71,'forge','gitea','{"repo":"org/repo"}',1,'now','now'),(15,71,'lab','gitlab','{"project":"org/repo"}',1,'now','now'),
		(16,72,'foreign','container','{}',1,'now','now'),(17,72,'repo','github','{"repo":"org/repo"}',1,'now','now')`)
	r := gin.New()
	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	controller.RegisterManagementCRUD(r, q, access, nil, nil)
	controller.RegisterSPAListReads(r, q, access)
	r.POST("/api/webhooks/repository/:hook_id", controller.RepositoryWebhook(&webhook.Receiver{Store: q}))
	const secret = "synthetic-secret-123"
	const path = "/api/webhooks/repositories"
	call := func(method, url, body string, status int) any {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if strings.HasPrefix(url, path) {
			req.Header.Set("Authorization", "Bearer "+token)
		} else {
			mac := hmac.New(sha256.New, []byte(secret))
			mac.Write([]byte(body))
			req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
			req.Header.Set("X-Github-Event", "workflow_run")
			req.Header.Set("X-Forgejo-Signature", hex.EncodeToString(mac.Sum(nil)))
			req.Header.Set("X-Forgejo-Event", "release")
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		var out any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != status || strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("%s %s: got %d want %d, response %s", method, url, rec.Code, status, rec.Body)
		}
		return out
	}
	const base = `{"tracker_source_id":10,"provider":"github","enabled":true,"secret":"` + secret + `"`
	for _, bad := range []string{
		`{"tracker_source_id":10,"provider":"github"}`, `{"tracker_source_id":10,"provider":"github","secret":"short"}`,
		base + `,"auth_mode":"hmac_sha256"}`, base + `,"config":{"secret":"hidden"}}`, base + `,"release_published":false,"workflow_success":false}`,
		base + `,"branches":["  "]}`, base + `,"workflows":["` + strings.Repeat("a", 201) + `"]}`, base + `,"linked_source_ids":null}`,
		strings.Replace(base, "github", "generic", 1) + `}`, strings.Replace(base, "github", "gitea", 1) + `}`,
		`{"tracker_source_id":15,"provider":"gitlab","auth_mode":"gitlab_signing","secret":"invalid-signing-token"}`,
	} {
		call("POST", path, bad, 400)
	}
	for _, ids := range []string{"10", "11,11", "13", "14", "16", "999", "0", "11.2"} {
		call("POST", path, base+`,"linked_source_ids":[`+ids+`]}`, 400)
	}
	created := call("POST", path, base+`,"release_published":false,"workflow_success":true,"linked_source_ids":[11,12],"branches":[" main ","main"],"workflows":["ci*"]}`, 201).(map[string]any)
	id := created["id"].(string)
	if created["auth_mode"] != "hmac" || created["secret_configured"] != true || created["release_published"] != false || !reflect.DeepEqual(created["branches"], []any{"main"}) {
		t.Fatal(created)
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM repository_webhooks WHERE secret LIKE 'gAAAAA%' AND length(source_identity)=64 AND json_array_length(config,'$.linked_source_ids')=2`)
	if list := call("GET", path, "", 200); !reflect.DeepEqual(list, []any{created}) {
		t.Fatal(list)
	}
	url := path + "/" + id
	const event = `{"action":"completed","repository":{"html_url":"https://github.com/org/repo"},"workflow_run":{"status":"completed","conclusion":"success","head_branch":"main","path":"ci.yml"}}`
	call("POST", "/api/webhooks/repository/"+id, event, 202)
	call("POST", "/api/webhooks/repository/"+id, strings.Replace(event, "main", "other", 1), 200)
	execQueue(t, q, `UPDATE source_refresh_requests SET state='failed' WHERE tracker_source_id=11`)
	items := call("GET", url+"/deliveries", "", 200).([]any)
	ignored, queued := items[0].(map[string]any), items[1].(map[string]any)
	requests := queued["requests"].([]any)
	if ignored["reason"] != "branches_mismatch" || !reflect.DeepEqual(ignored["requests"], []any{}) || queued["state"] != "pending" || len(queued) != 7 || len(requests) != 3 || requests[1].(map[string]any)["source_key"] != "image" {
		t.Fatal(items)
	}
	call("PUT", url, `{"tracker_source_id":17,"provider":"github"}`, 400)
	updated := call("PUT", url, `{"tracker_source_id":10,"provider":"github","enabled":true,"workflow_success":false}`, 200).(map[string]any)
	if updated["release_published"] != true || updated["workflow_success"] != false || !reflect.DeepEqual(updated["linked_source_ids"], []any{}) {
		t.Fatal(updated)
	}
	hook, err := q.RepositoryHook(t.Context(), id)
	if err != nil || string(hook.Secret) != secret || hook.Generation != 2 {
		t.Fatal("secret was not preserved or generation was not advanced", err)
	}
	eqQuery(t, q, "2", `SELECT count(*) FROM source_refresh_requests WHERE state='ignored' AND reason='configuration_changed'`)
	execQueue(t, q, `UPDATE repository_webhooks SET config='{"secret":"hidden","extra":true,"branches":null,"release_published":true}'`)
	legacy := call("GET", path, "", 200).([]any)[0].(map[string]any)
	if !reflect.DeepEqual(legacy, updated) {
		t.Fatal(legacy)
	}
	execQueue(t, q, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at) VALUES('fetch','fixture','one','fixture','queued',json_object('webhook_id',?),0,0,0,0,0,0)`, id)
	call("PUT", url, `{"tracker_source_id":10,"provider":"github","enabled":false}`, 200)
	eqQuery(t, q, "cancelled", `SELECT state FROM tasks WHERE dedupe_key='one'`)
	forge := call("POST", path, `{"tracker_source_id":14,"provider":"forgejo","secret":"`+secret+`"}`, 201).(map[string]any)
	call("PUT", path+"/"+forge["id"].(string), `{"tracker_source_id":14,"provider":"gitea"}`, 400)
	execQueue(t, q, `INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,enabled,created_at,updated_at) VALUES(18,71,'codeberg','forgejo','{"repo":"org/repo"}',1,'now','now')`)
	nativeForge := call("POST", path, `{"tracker_source_id":18,"provider":"forgejo","enabled":true,"release_published":true,"secret":"`+secret+`"}`, 201).(map[string]any)
	const forgeEvent = `{"action":"published","release":{"tag_name":"v1"},"repository":{"html_url":"https://codeberg.org/org/repo"}}`
	call("POST", "/api/webhooks/repository/"+nativeForge["id"].(string), forgeEvent, 202)
	lab := call("POST", path, `{"tracker_source_id":15,"provider":"gitlab","auth_mode":"gitlab_token","secret":"`+secret+`"}`, 201).(map[string]any)
	const signing = `{"tracker_source_id":15,"provider":"gitlab","auth_mode":"gitlab_signing"`
	call("PUT", path+"/"+lab["id"].(string), signing+`}`, 400)
	call("PUT", path+"/"+lab["id"].(string), signing+`,"secret":"whsec_MDEyMzQ1Njc4OWFiY2RlZg=="}`, 200)
}
