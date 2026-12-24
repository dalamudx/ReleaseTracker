package runtimeprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHelmMarkers(t *testing.T) {
	for _, scenario := range []string{"annotation", "label", "empty", "empty_null", "missing_items", "paged", "repeated_page", "changed_version", "remaining", "wrong_namespace", "denied", "unconfigured"} {
		t.Run(scenario, func(t *testing.T) {
			calls := 0
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "GET" || r.Header.Get("Accept") != "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1" || r.URL.Query().Get("limit") != "128" {
					t.Error("unexpected inventory request")
				}
				if scenario == "denied" {
					w.WriteHeader(403)
					return
				}
				meta := map[string]any{"resourceVersion": "10"}
				items := []any{}
				if strings.HasSuffix(r.URL.Path, "/deployments") && !strings.HasPrefix(scenario, "empty") {
					labels := map[string]any{"collision": "label"}
					annotations := map[string]any{"collision": "annotation"}
					if scenario == "label" {
						labels["app.kubernetes.io/instance"] = "fixture"
					} else {
						annotations["meta.helm.sh/release-name"] = "fixture"
					}
					namespace, uid := "test", "first"
					if scenario == "wrong_namespace" {
						namespace = "other"
					}
					if r.URL.Query().Get("continue") != "" {
						uid = "second"
						if scenario == "changed_version" {
							meta["resourceVersion"] = "11"
						}
					}
					if (scenario == "paged" || scenario == "changed_version") && uid == "first" || scenario == "repeated_page" {
						meta["continue"] = "next"
					}
					if scenario == "remaining" {
						meta["remainingItemCount"] = 1
					}
					items = append(items, map[string]any{"metadata": map[string]any{"uid": uid, "name": uid, "namespace": namespace, "labels": labels, "annotations": annotations}})
				}
				out := map[string]any{"kind": "PartialObjectMetadataList", "apiVersion": "meta.k8s.io/v1", "metadata": meta, "items": items}
				if scenario == "empty_null" {
					out["items"] = nil
				}
				if scenario == "missing_items" {
					delete(out, "items")
				}
				json.NewEncoder(w).Encode(out)
			}))
			defer srv.Close()
			m := kubeMaterial(t, srv, "a", "")
			m.Config["namespaces"] = []any{"test"}
			k, e := NewKubernetes(m)
			if e != nil {
				t.Fatal(e)
			}
			defer k.Close()
			ns := "test"
			if scenario == "unconfigured" {
				ns = "other"
			}
			got, e := k.HelmMarkers(t.Context(), ns, "fixture")
			switch scenario {
			case "annotation", "label", "empty", "empty_null", "paged":
				want := 1
				if scenario == "paged" {
					want = 2
				}
				if e != nil || len(got) != want || !strings.HasPrefix(scenario, "empty") && got[0]["collision"] != "label" || calls < 3 {
					t.Fatal("incorrect markers", got, e, calls)
				}
			default:
				if e == nil || got != nil || scenario == "unconfigured" && calls != 0 {
					t.Fatal("incomplete or unauthorized inventory accepted", got, e, calls)
				}
			}
		})
	}
}

func TestMarkHelmWorkloads(t *testing.T) {
	const manifest = "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web}\nspec: {template: {spec: {containers: [{name: web, image: 'nginx:1', env: [{name: TOKEN, value: private}]}]}}}\n---\napiVersion: v1\nkind: Service\nmetadata: {name: web}\n"
	owner := map[string]string{"releasetracker.io/managed-by": "fixture", "releasetracker.io/target-id": "unit", "releasetracker.io/schema": "1", "releasetracker.io/deployment-id": "7"}
	for _, scenario := range []string{"ok", "foreign_release", "foreign_owner", "superseded", "reinstalled", "conflict", "lost_ack"} {
		t.Run(scenario, func(t *testing.T) {
			patches := 0
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				out := map[string]any{"kind": "PartialObjectMetadata", "apiVersion": "meta.k8s.io/v1"}
				switch r.URL.Path {
				case "/prefix/api/v1/namespaces/test/secrets/sh.helm.release.v1.app.v2":
					status, uid := "deployed", "record"
					if scenario == "superseded" {
						status = "superseded"
					}
					if scenario == "reinstalled" {
						uid = "other"
					}
					out["metadata"] = map[string]any{"namespace": "test", "name": "sh.helm.release.v1.app.v2", "uid": uid, "labels": map[string]string{"version": "2", "owner": "helm", "name": "app", "status": status}}
				case "/prefix/apis/apps/v1/namespaces/test/deployments/web":
					annotations := map[string]string{"meta.helm.sh/release-name": "app", "meta.helm.sh/release-namespace": "test"}
					if scenario == "foreign_release" {
						annotations["meta.helm.sh/release-name"] = "other"
					}
					if scenario == "foreign_owner" {
						annotations["releasetracker.io/managed-by"] = "other"
					}
					if r.Method == http.MethodPatch {
						patches++
						var body map[string]map[string]any
						if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 1 || len(body["metadata"]) != 3 || body["metadata"]["uid"] != "workload" || body["metadata"]["resourceVersion"] != "6" {
							t.Error("expected metadata-only conditional patch")
						}
						if scenario == "conflict" {
							w.WriteHeader(http.StatusConflict)
							return
						}
						if scenario != "lost_ack" {
							for key, value := range body["metadata"]["annotations"].(map[string]any) {
								annotations[key] = value.(string)
							}
						}
					}
					out["metadata"] = map[string]any{"namespace": "test", "name": "web", "uid": "workload", "generation": 2, "resourceVersion": "6", "annotations": annotations}
				default:
					t.Error("unexpected resource", r.URL.Path)
				}
				json.NewEncoder(w).Encode(out)
			}))
			defer srv.Close()
			m := kubeMaterial(t, srv, "a", "")
			m.Config["namespaces"] = []any{"test"}
			k, err := NewKubernetes(m)
			if err != nil {
				t.Fatal(err)
			}
			defer k.Close()
			workloads, err := k.MarkHelmWorkloads(t.Context(), "test", "app", 2, "record", manifest, owner)
			if err == nil {
				row := obj(workloads["Deployment/web"])
				raw, _ := json.Marshal(row)
				if obj(row["metadata"])["uid"] != "workload" || !strings.Contains(string(raw), "nginx:1") || strings.Contains(string(raw), "private") {
					t.Fatal(row)
				}
			}
			want := 0
			if scenario == "ok" || scenario == "conflict" || scenario == "lost_ack" {
				want = 1
			}
			if (err == nil) != (scenario == "ok") || patches != want {
				t.Fatal(err, patches)
			}
		})
	}
}
