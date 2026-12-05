package runtimeprobe

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"io"
	"k8s.io/client-go/rest"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func kubeMaterial(t *testing.T, srv *httptest.Server, selection, label string) domain.Material {
	t.Helper()
	ca := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	cluster := map[string]string{"server": srv.URL + "/prefix", "certificate-authority-data": ca}
	if label == "mounted-ca" {
		delete(cluster, "certificate-authority-data")
		dir := t.TempDir()
		t.Setenv(kubeCADirEnv, dir)
		file := filepath.Join(dir, "ca.pem")
		if e := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600); e != nil {
			t.Fatal(e)
		}
		cluster["certificate-authority"] = file
	}
	users, contexts := []any{}, []any{}
	for _, s := range []string{"a", "b", "denied"} {
		users = append(users, map[string]any{"name": s, "user": map[string]string{"token": "fixture-" + s}})
		contexts = append(contexts, map[string]any{"name": s, "context": map[string]string{"cluster": "local", "user": s}})
	}
	raw, e := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Config", "current-context": "a", "users": users, "contexts": contexts, "clusters": []any{map[string]any{"name": "local", "cluster": cluster}}})
	if e != nil {
		t.Fatal(e)
	}
	m := domain.Material{ID: 1, Kind: "kubernetes", Config: map[string]any{}, Secrets: map[string]any{"kubeconfig": string(raw)}}
	if selection != "" {
		m.Config["context"] = selection
	}
	return m
}
func TestReleasedKube(t *testing.T) {
	path := os.Getenv("RT_KUBE_PROBE")
	if path == "" {
		t.Skip("requires released Kubernetes oracle")
	}
	data, e := os.ReadFile(filepath.Join(path, "kube.json"))
	if e != nil {
		t.Fatal(e)
	}
	var cases []struct {
		Label  string
		Items  []string
		Status int
	}
	if e = json.Unmarshal(data, &cases); e != nil || len(cases) != 4 {
		t.Fatal(e, len(cases))
	}
	for _, v := range cases {
		t.Run(v.Label, func(t *testing.T) {
			selection := map[string]string{"denied": "denied", "override": "b"}[v.Label]
			marker := selection
			if marker == "" {
				marker = "a"
			}
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/prefix/api/v1/namespaces" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer fixture-"+marker {
					t.Error("unexpected namespace request")
				}
				if marker == "denied" {
					http.Error(w, "untrusted private detail", 403)
					return
				}
				io.WriteString(w, `{"items":[{"metadata":{"name":"zeta"}},{"metadata":{"name":"alpha"}},{"metadata":{"name":"alpha"}}]}`)
			}))
			defer srv.Close()
			c, e := NewKubernetes(kubeMaterial(t, srv, selection, v.Label))
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			names, e := c.Namespaces(t.Context())
			if (v.Status == 200) != (e == nil) || !reflect.DeepEqual(names, v.Items) || e != nil && e != ErrAuth {
				t.Fatal(v.Label, e, names)
			}
		})
	}
}
func TestKubeNoImplicitIdentity(t *testing.T) {
	m := domain.Material{Kind: "kubernetes", Config: map[string]any{}, Secrets: map[string]any{}}
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "must-not-read"))
	calls := 0
	lookup := func() (*rest.Config, error) {
		calls++
		return &rest.Config{Host: "https://fixture.invalid", TLSClientConfig: rest.TLSClientConfig{CAFile: "/fixture/ca"}}, nil
	}
	if _, e := kubeConfig(m, lookup); e != ErrAuth || calls != 0 {
		t.Fatal(e, calls)
	}
	m.Config["in_cluster"] = true
	if _, e := kubeConfig(m, lookup); e != nil || calls != 1 {
		t.Fatal(e, calls)
	}
	m.Config["in_cluster"] = "true"
	if _, e := kubeConfig(m, lookup); e != domain.ErrMaterial || calls != 1 {
		t.Fatal(e, calls)
	}
}
func TestKubeRejectsUntrustedCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unverified request") }))
	defer srv.Close()
	m := kubeMaterial(t, srv, "a", "")
	var cfg map[string]any
	json.Unmarshal([]byte(m.Secrets["kubeconfig"].(string)), &cfg)
	delete(cfg["clusters"].([]any)[0].(map[string]any)["cluster"].(map[string]any), "certificate-authority-data")
	b, _ := json.Marshal(cfg)
	m.Secrets["kubeconfig"] = string(b)
	c, e := NewKubernetes(m)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	_, e = c.Namespaces(context.Background())
	if e != ErrRequest || strings.Contains(e.Error(), srv.URL) {
		t.Fatal("untrusted certificate accepted or diagnostic leaked", e)
	}
}
