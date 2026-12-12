package runtimeprobe

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestWorkloadSubmission(t *testing.T) {
	for _, mode := range []string{"accepted", "gate-denied", "changed-before", "api-conflict", "lost-reply", "wrong-uid", "missing-marker", "wrong-image"} {
		t.Run(mode, func(t *testing.T) {
			var gets, patches, gates atomic.Int32
			sentinel := errors.New("gate refused")
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/prefix/apis/apps/v1/namespaces/test/deployments/fixture" || r.Header.Get("Authorization") != "Bearer fixture-a" {
					t.Error("unexpected route or identity")
				}
				uid, rv, image, gen := "one", "11", "nginx:1", 1
				annotations := map[string]string{}
				switch r.Method {
				case "GET":
					if gets.Add(1) > 1 && mode == "changed-before" {
						rv = "12"
					}
				case "PATCH":
					patches.Add(1)
					if gates.Load() != 1 || r.Header.Get("Content-Type") != "application/strategic-merge-patch+json" {
						t.Error("write without checkpoint or wrong patch type")
					}
					var patch struct {
						Metadata map[string]string
						Spec     struct {
							Template struct {
								Metadata struct{ Annotations map[string]string }
								Spec     struct{ Containers []ContainerImage }
							}
						}
					}
					if json.NewDecoder(r.Body).Decode(&patch) != nil || patch.Metadata["uid"] != uid || patch.Metadata["resourceVersion"] != rv || len(patch.Spec.Template.Spec.Containers) != 1 || patch.Spec.Template.Spec.Containers[0].Image != "nginx:2" {
						t.Error("patch differs from review")
					}
					if mode == "api-conflict" {
						w.WriteHeader(409)
						return
					}
					if mode == "lost-reply" {
						w.Write([]byte(`{"incomplete"`))
						return
					}
					rv, image, gen = "12", "nginx:2", 2
					annotations = patch.Spec.Template.Metadata.Annotations
					if mode == "wrong-uid" {
						uid = "two"
					}
					if mode == "wrong-image" {
						image = "nginx:other"
					}
					if mode == "missing-marker" {
						annotations = nil
					}
				default:
					t.Error(r.Method)
				}
				json.NewEncoder(w).Encode(map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": map[string]any{"uid": uid, "name": "fixture", "namespace": "test", "resourceVersion": rv, "generation": gen}, "spec": map[string]any{"template": map[string]any{"metadata": map[string]any{"annotations": annotations}, "spec": map[string]any{"containers": []any{map[string]string{"name": "web", "image": image, "imagePullPolicy": "Always"}}}}}})
			}))
			defer srv.Close()
			m := kubeMaterial(t, srv, "a", "")
			m.Config["namespace"] = "test"
			k, e := NewKubernetes(m)
			if e != nil {
				t.Fatal(e)
			}
			defer k.Close()
			markers := map[string]string{"releasetracker.io/managed-by": "fixture"}
			plan, e := k.ReviewWorkloadUpdate(t.Context(), WorkloadRef{Namespace: "test", Kind: "Deployment", Name: "fixture"}, map[string]WorkloadImage{"web": {Image: "nginx:2"}}, markers)
			if e != nil || plan == nil {
				t.Fatal(e)
			}
			want := plan.Fingerprint()
			markers["releasetracker.io/managed-by"] = "changed-after-review"
			out, e := plan.Submit(t.Context(), func(ctx context.Context, key string) error {
				gates.Add(1)
				if key != want {
					t.Fatal("mutated review")
				}
				if mode == "gate-denied" {
					return sentinel
				}
				return nil
			})
			n := int32(1)
			switch mode {
			case "changed-before":
				n = 0
				if e != ErrWorkloadChanged || gates.Load() != 0 {
					t.Fatal(e)
				}
			case "gate-denied":
				n = 0
				if e != sentinel {
					t.Fatal(e)
				}
			case "accepted":
				if e != nil || out.Generation != 2 {
					t.Fatal(e)
				}
			case "api-conflict":
				if e != ErrWorkloadChanged {
					t.Fatal(e)
				}
			default:
				if e != ErrSubmissionUnknown {
					t.Fatal(e)
				}
			}
			if patches.Load() != n {
				t.Fatal("unexpected PATCH count", patches.Load())
			}
		})
	}
}
