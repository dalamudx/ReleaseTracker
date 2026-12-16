package sqlite

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	domain "github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestDiscoveryRechecksLiveInputs(t *testing.T) {
	for _, tc := range []struct {
		name, mutation string
		status         int
	}{
		{"unchanged", "", 200},
		{"renamed", `UPDATE deployment_environments SET name='renamed' WHERE id=20`, 200},
		{"endpoint changed", `UPDATE deployment_environments SET config=json_set(config,'$.endpoint_id',2) WHERE id=20`, 409},
		{"credential rotated", `UPDATE credentials SET secrets='{"api_key":"new-test-key"}' WHERE id=20`, 409},
		{"connection removed", `DELETE FROM deployment_environments WHERE id=20`, 404},
		{"session revoked", `DELETE FROM sessions`, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, _ := newTestQueue(t)
			token := fixtureApprover(t, q)
			execQueue(t, q, `INSERT INTO credentials(id,name,type,token,secrets,created_at,updated_at) VALUES(20,'test','portainer_runtime','','{"api_key":"old-test-key"}','now','now'); INSERT INTO deployment_environments(id,name,type,enabled,credential_id,config,created_at,updated_at) VALUES(20,'test','portainer',1,20,'{"base_url":"https://fixture.invalid","endpoint_id":1}','now','now')`)
			calls := 0
			router := gin.New()
			controller.RegisterRuntimeDiscovery(router, q, func(ctx context.Context, m domain.Material) (any, error) {
				calls++
				if m.Secrets["api_key"] != "old-test-key" {
					t.Fatal("wrong credential at start")
				}
				if tc.mutation != "" {
					execQueue(t, q, tc.mutation)
				}
				return []string{"private-endpoint-name"}, nil
			})
			req := httptest.NewRequest("POST", "/api/deployment-environments/discover-portainer-endpoints", strings.NewReader(`{"id":20}`))
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if calls != 1 || w.Code != tc.status || strings.Contains(w.Body.String(), "private-endpoint-name") != (tc.status == 200) || strings.Contains(w.Body.String(), "test-key") {
				t.Fatalf("discovery status %d, expected %d; calls %d", w.Code, tc.status, calls)
			}
		})
	}
}
func TestReleasedRuntimeDiscoveryHTTP(t *testing.T) {
	dir := os.Getenv("RT_KUBE_PROBE")
	if dir == "" {
		t.Skip("requires runtime-kube released admin oracle")
	}
	load := func(name string, v any) {
		t.Helper()
		b, e := os.ReadFile(filepath.Join(dir, name))
		if e != nil {
			t.Fatal(e)
		}
		if e = json.Unmarshal(b, v); e != nil {
			t.Fatal(e)
		}
	}
	type vector struct {
		ID     int64
		Label  string
		Body   map[string]any
		Status int
		Items  []string
		Calls  []string
	}
	var cases, extra []vector
	load("kube.json", &cases)
	load("draft.json", &extra)
	if len(cases) != 4 || len(extra) != 8 {
		t.Fatal("incomplete oracle")
	}
	for i, v := range cases {
		cases[i].Body = map[string]any{"id": v.ID}
		marker := map[string]string{"default": "a", "override": "b", "denied": "denied", "mounted-ca": "a"}[v.Label]
		cases[i].Calls = []string{"Bearer fixture-" + marker}
	}
	cases = append(cases, extra...)
	cert, e := tls.LoadX509KeyPair(filepath.Join(dir, "replay-ca.pem"), filepath.Join(dir, "replay-key.pem"))
	if e != nil {
		t.Fatal(e)
	}
	seen := make(chan string, 8)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Authorization")
		seen <- key
		if r.Method != "GET" || r.URL.Path != "/prefix/api/v1/namespaces" {
			t.Error("unexpected runtime request")
		}
		if key == "Bearer fixture-denied" {
			http.Error(w, "private rejection", 403)
			return
		}
		io.WriteString(w, `{"items":[{"metadata":{"name":"zeta"}},{"metadata":{"name":"alpha"}}]}`)
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	defer server.Close()
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	caDir := t.TempDir()
	caFile := filepath.Join(caDir, "ca.pem")
	b, e := os.ReadFile(filepath.Join(dir, "replay-ca.pem"))
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(caFile, b, 0600); e != nil {
		t.Fatal(e)
	}
	t.Setenv("RELEASETRACKER_KUBE_CA_DIR", caDir)
	router := gin.New()
	controller.RegisterRuntimeDiscovery(router, q, func(ctx context.Context, m domain.Material) (any, error) {
		var cfg map[string]any
		if e := json.Unmarshal([]byte(m.Secrets["kubeconfig"].(string)), &cfg); e != nil {
			t.Fatal(e)
		}
		cluster := cfg["clusters"].([]any)[0].(map[string]any)["cluster"].(map[string]any)
		cluster["server"] = server.URL + "/prefix"
		if cluster["certificate-authority"] != nil {
			cluster["certificate-authority"] = caFile
		}
		b, e := json.Marshal(cfg)
		if e != nil {
			t.Fatal(e)
		}
		m.Secrets["kubeconfig"] = string(b)
		return runtimeprobe.Discover(ctx, m)
	})
	token, e := os.ReadFile(filepath.Join(dir, "access"))
	if e != nil {
		t.Fatal(e)
	}
	var port []struct {
		Label  string
		Body   map[string]any
		Status int
		Items  []map[string]any
		Calls  []string
	}
	load("portainer-form.json", &port)
	if len(port) != 5 {
		t.Fatal("incomplete Portainer oracle")
	}
	pSeen := make(chan string, 8)
	ps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "fixture-portainer" || r.URL.Path != "/prefix/api/endpoints" {
			t.Error("wrong endpoint credential or URL")
		}
		pSeen <- r.Method
		io.WriteString(w, `[{"Id":5,"Name":"Fixture","Type":2,"Status":1}]`)
	}))
	defer ps.Close()
	pr := gin.New()
	controller.RegisterRuntimeDiscovery(pr, q, func(ctx context.Context, m domain.Material) (any, error) {
		if m.Config["base_url"] != "https://portainer.invalid/prefix" {
			t.Fatal("wrong stored endpoint")
		}
		m.Config["base_url"] = ps.URL + "/prefix"
		return runtimeprobe.Discover(ctx, m)
	})
	for _, v := range port {
		b, _ := json.Marshal(v.Body)
		r := httptest.NewRequest("POST", "/api/deployment-environments/discover-portainer-endpoints", strings.NewReader(string(b)))
		r.Header.Set("Authorization", "Bearer "+string(token))
		w := httptest.NewRecorder()
		pr.ServeHTTP(w, r)
		var out struct{ Items []map[string]any }
		if json.Unmarshal(w.Body.Bytes(), &out) != nil || w.Code != v.Status || !reflect.DeepEqual(out.Items, v.Items) || len(v.Calls) != len(pSeen) {
			t.Fatal("Portainer", v.Label, w.Code)
		}
		for _, want := range v.Calls {
			if <-pSeen != want {
				t.Fatal("wrong read method")
			}
		}
	}
	for _, tc := range append(cases, vector{Label: "no-csrf", Body: cases[0].Body, Status: 403}, vector{Label: "revoked", Body: cases[0].Body, Status: 401}) {
		if tc.Label == "revoked" {
			execQueue(t, q, `DELETE FROM sessions`)
		}
		raw, _ := json.Marshal(tc.Body)
		req := httptest.NewRequest("POST", "/api/deployment-environments/discover-kubernetes-namespaces", strings.NewReader(string(raw)))
		if tc.Label == "no-csrf" {
			req.Header.Set("Cookie", "releasetracker-access="+string(token))
		} else {
			req.Header.Set("Authorization", "Bearer "+string(token))
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		var out struct {
			Items  []string
			Detail string
		}
		if e = json.Unmarshal(w.Body.Bytes(), &out); e != nil || w.Code != tc.Status || !reflect.DeepEqual(out.Items, tc.Items) || strings.Contains(out.Detail, "fixture") || strings.Contains(out.Detail, "private") {
			t.Fatalf("%s: status %d expected %d", tc.Label, w.Code, tc.Status)
		}
		if len(seen) != len(tc.Calls) {
			t.Fatal(tc.Label, "unexpected outgoing call count", len(seen))
		}
		for _, want := range tc.Calls {
			if <-seen != want {
				t.Fatal(tc.Label, "wrong outgoing credential")
			}
		}
	}
	eqQuery(t, q, "0", `SELECT COUNT(*) FROM tasks`)
}
