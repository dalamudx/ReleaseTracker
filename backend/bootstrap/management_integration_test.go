package bootstrap_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/bootstrap"
	"github.com/dalamudx/ReleaseTracker/backend/repository/sqlite"
	"github.com/gin-gonic/gin"
)

func TestManagementAPIAndWorkerLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	bootstrap.InitTestDB(t, dir)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + ln.Addr().String()
	srvCtx, srvCancel := context.WithCancel(t.Context())
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- bootstrap.ServeFull(srvCtx, ln, bootstrap.FullServerOptions{DataDir: dir})
	}()
	defer func() {
		srvCancel()
		select {
		case err := <-srvDone:
			if err != nil {
				t.Errorf("ServeFull graceful shutdown error: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("ServeFull did not drain workers and stop in time")
		}
	}()

	// Wait for /api/health/ready
	ready := false
	for i := 0; i < 60; i++ {
		resp, err := http.Get(base + "/api/health/ready")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				ready = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Fatal("server never became ready")
	}

	// Exercise the fresh server before completing setup through the recovery CLI.
	status, err := http.Get(base + "/api/auth/setup/status")
	if err != nil {
		t.Fatal(err)
	}
	var setup struct{ Required bool }
	err = json.NewDecoder(status.Body).Decode(&setup)
	status.Body.Close()
	if err != nil || !setup.Required {
		t.Fatal("fresh server must require setup")
	}
	const bootPw = "management-test-password"
	if _, err := sqlite.ResetAdminPassword(t.Context(), dir, bootPw); err != nil {
		t.Fatal(err)
	}

	// Login as admin via /api/auth/login
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	loginBody, _ := json.Marshal(map[string]string{"username": "admin", "password": bootPw})
	lResp, err := client.Post(base+"/api/auth/login", "application/json", bytes.NewReader(loginBody))
	if err != nil || lResp.StatusCode != 200 {
		t.Fatalf("login failed: %v %v", err, lResp)
	}
	var loginOut map[string]any
	_ = json.NewDecoder(lResp.Body).Decode(&loginOut)
	lResp.Body.Close()
	tokObj, _ := loginOut["token"].(map[string]any)
	token, _ := tokObj["access_token"].(string)
	if token == "" {
		t.Fatalf("missing access_token: %v", loginOut)
	}

	doJSON := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, base+path, rdr)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		out := map[string]any{}
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}

	// 1. Deployment Environment CRUD
	code, rc := doJSON("POST", "/api/deployment-environments", map[string]any{
		"name":    "local-docker",
		"type":    "docker",
		"enabled": true,
		"config":  map[string]any{"socket": "/var/run/docker.sock"},
	})
	if code != 200 {
		t.Fatalf("create deployment environment: %d %v", code, rc)
	}
	rcID := int64(rc["id"].(float64))

	code, gotRC := doJSON("GET", fmt.Sprintf("/api/deployment-environments/%d", rcID), nil)
	if code != 200 || gotRC["name"] != "local-docker" {
		t.Fatalf("get deployment environment: %d %v", code, gotRC)
	}
	code, _ = doJSON("PUT", fmt.Sprintf("/api/deployment-environments/%d", rcID), map[string]any{"name": "local-docker-updated"})
	if code != 200 {
		t.Fatalf("update deployment environment: %d", code)
	}

	// 2. Create tracker with one container source and one github source
	code, trkCreate := doJSON("POST", "/api/trackers", map[string]any{
		"name":                         "test-app",
		"enabled":                      true,
		"primary_changelog_source_key": "gh",
		"channels":                     []map[string]any{{"name": "stable", "type": "release"}},
		"sources": []map[string]any{
			{
				"source_key":       "img",
				"source_type":      "container",
				"enabled":          true,
				"source_config":    map[string]any{"registry": "docker.io", "image": "library/nginx"},
				"release_channels": []map[string]any{{"release_channel_key": "stable", "name": "stable", "type": "release"}},
			},
			{
				"source_key":       "gh",
				"source_type":      "github",
				"enabled":          true,
				"source_config":    map[string]any{"repo": "org/repo"},
				"release_channels": []map[string]any{{"release_channel_key": "stable", "name": "stable", "type": "release"}},
			},
		},
	})
	if code != 200 && code != 201 {
		t.Fatalf("create tracker failed: %d %v", code, trkCreate)
	}
	code, trk := doJSON("GET", "/api/trackers/test-app/config", nil)
	if code != 200 {
		t.Fatalf("get tracker config: %d %v", code, trk)
	}
	sources := trk["sources"].([]any)
	var containerSrcID, githubSrcID int64
	for _, s := range sources {
		m := s.(map[string]any)
		switch m["source_key"] {
		case "img":
			containerSrcID = int64(m["id"].(float64))
		case "gh":
			githubSrcID = int64(m["id"].(float64))
		}
	}
	if containerSrcID == 0 || githubSrcID == 0 {
		t.Fatalf("missing source IDs: %d / %d", containerSrcID, githubSrcID)
	}

	// 3. Repository Webhook CRUD & deliveries
	code, hook := doJSON("POST", "/api/webhooks/repositories", map[string]any{
		"tracker_source_id": githubSrcID,
		"provider":          "github",
		"enabled":           true,
		"auth_mode":         "hmac",
		"secret":            "test-webhook-secret-1234",
		"release_published": false,
		"workflow_success":  true,
		"branches":          []string{"main"},
		"workflows":         []string{"publish"},
		"linked_source_ids": []int64{containerSrcID},
	})
	if code != 201 || hook["release_published"] != false || hook["workflow_success"] != true || hook["secret_configured"] != true {
		t.Fatalf("create webhook: %d %v", code, hook)
	}
	hookID := hook["id"].(string)
	code, _ = doJSON("PUT", "/api/webhooks/repositories/"+hookID, map[string]any{
		"tracker_source_id": githubSrcID,
		"provider":          "github",
		"enabled":           false,
		"auth_mode":         "hmac",
		"release_published": true,
		"workflow_success":  false,
	})
	if code != 200 {
		t.Fatalf("update webhook: %d", code)
	}
	reqDel, _ := http.NewRequest("GET", base+"/api/webhooks/repositories/"+hookID+"/deliveries", nil)
	reqDel.Header.Set("Authorization", "Bearer "+token)
	respDel, err := client.Do(reqDel)
	if err != nil || respDel.StatusCode != 200 {
		t.Fatalf("list webhook deliveries: %v %v", err, respDel)
	}
	respDel.Body.Close()
	code, _ = doJSON("DELETE", "/api/webhooks/repositories/"+hookID, nil)
	if code != 204 {
		t.Fatalf("delete webhook: %d", code)
	}

	// 4. Executor CRUD, GitHub source rejection, preview and connection deletion guard
	code, badExec := doJSON("POST", "/api/executors", map[string]any{
		"name":                        "bad-git-exec",
		"deployment_environment_type": "docker",
		"deployment_environment_id":   rcID,
		"tracker_source_id":           githubSrcID,
		"channel_name":                "stable",
		"target_ref":                  map[string]any{"mode": "container", "container": "web"},
	})
	if code != 400 {
		t.Fatalf("expected 400 when binding a GitHub source, got %d %v", code, badExec)
	}
	code, prev := doJSON("POST", "/api/executors/configuration-preview", map[string]any{
		"configuration": map[string]any{
			"name":                        "good-docker-exec",
			"deployment_environment_type": "docker",
			"deployment_environment_id":   rcID,
			"tracker_source_id":           containerSrcID,
			"channel_name":                "stable",
			"target_ref":                  map[string]any{"mode": "container", "container": "web"},
		},
	})
	if code != 200 || prev["mutation_performed"] != false || prev["comparison_error"] != "no_deployable_version" || prev["configuration_diff"] != nil || prev["checked_at"] == nil {
		t.Fatalf("configuration preview: %d %v", code, prev)
	}
	code, ex := doJSON("POST", "/api/executors", map[string]any{
		"name":                        "good-docker-exec",
		"deployment_environment_type": "docker",
		"deployment_environment_id":   rcID,
		"tracker_source_id":           containerSrcID,
		"channel_name":                "stable",
		"target_ref":                  map[string]any{"mode": "container", "container": "web"},
	})
	if code != 200 {
		t.Fatalf("create executor: %d %v", code, ex)
	}
	exID := int64(ex["id"].(float64))
	code, _ = doJSON("DELETE", fmt.Sprintf("/api/deployment-environments/%d", rcID), nil)
	if code != 409 {
		t.Fatalf("expected 409 deleting referenced deployment environment, got %d", code)
	}
	code, _ = doJSON("PUT", fmt.Sprintf("/api/executors/%d", exID), map[string]any{
		"name":                        "good-docker-exec-v2",
		"deployment_environment_type": "docker",
		"deployment_environment_id":   rcID,
		"tracker_source_id":           containerSrcID,
		"channel_name":                "stable",
		"auto_update_policy":          "minor",
		"target_ref":                  map[string]any{"mode": "container", "container": "web"},
	})
	if code != 200 {
		t.Fatalf("update executor: %d", code)
	}
	code, _ = doJSON("DELETE", fmt.Sprintf("/api/executors/%d", exID), nil)
	if code != 200 {
		t.Fatalf("delete executor: %d", code)
	}
	code, _ = doJSON("DELETE", fmt.Sprintf("/api/deployment-environments/%d", rcID), nil)
	if code != 200 {
		t.Fatalf("delete deployment environment: %d", code)
	}

	// 5. Task resolve validation
	code, _ = doJSON("POST", "/api/tasks/999999/resolve", map[string]any{"remote_stopped": true, "state_verified": false})
	if code != 422 {
		t.Fatalf("expected 422 when state_verified=false, got %d", code)
	}
	code, _ = doJSON("POST", "/api/tasks/999999/resolve", map[string]any{"remote_stopped": true, "state_verified": true})
	if code != 409 {
		t.Fatalf("expected 409 resolving non-interrupted task, got %d", code)
	}
}
