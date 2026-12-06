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
