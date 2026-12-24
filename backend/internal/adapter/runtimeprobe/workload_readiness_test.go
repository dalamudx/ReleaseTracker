package runtimeprobe

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPinnedDeploymentReadiness(t *testing.T) {
	type obj = map[string]any
	dig := "sha256:" + strings.Repeat("1", 64)
	image := "nginx@" + dig
	for _, v := range []struct{ mode, outcome string }{{"matched", "healthy"}, {"not-ready", "pending"}, {"deadline", "healthy"}, {"pull-blob", "pending"}, {"pull-incomplete", "pending"}, {"pull-denied", "pending"}, {"pull-auth", "unhealthy"}, {"pull-foreign", "pending"}, {"pull-old", "pending"}, {"pull-sidecar", "pending"}, {"pull-oom", "unhealthy"}, {"stateful-owned", "healthy"}, {"stateful-foreign", "pending"}, {"daemon-owned", "healthy"}, {"daemon-foreign", "pending"}, {"tag-exact", "healthy"}, {"tag-only-id", "unknown"}, {"tag-member", "healthy"}, {"pinned-member", "healthy"}, {"tag-503", "unknown"}, {"pinned-503", "unknown"}, {"tag-mismatch", "unhealthy"}, {"pinned-mismatch", "superseded"}, {"lost-baseline", "unknown"}, {"other-target", "superseded"}, {"uid", "superseded"}, {"later-generation", "superseded"}, {"foreign-rs", "pending"}, {"foreign-pod", "pending"}, {"ambiguous-list", "unknown"}, {"old-pod", "pending"}, {"wrong-digest", "unknown"}, {"no-proof", "unknown"}, {"missing-restarts", "pending"}} {
		t.Run(v.mode, func(t *testing.T) {
			kind, path := "Deployment", "deployments"
			if strings.HasPrefix(v.mode, "stateful-") {
				kind, path = "StatefulSet", "statefulsets"
			}
			if strings.HasPrefix(v.mode, "daemon-") {
				kind, path = "DaemonSet", "daemonsets"
			}
			image := image
			if strings.HasPrefix(v.mode, "tag-") {
				image = "nginx:stable"
			}
			now := time.Now().UTC().Truncate(time.Second)
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Fatal("unexpected mutation")
				}
				owner := func(kind, id string) []obj { return []obj{{"controller": true, "kind": kind, "uid": id}} }
				container := obj{"name": "web", "image": image}
				var out any
				switch {
				case strings.HasSuffix(r.URL.Path, "/"+path+"/fixture"):
					uid, gen := "target", 2
					if v.mode == "uid" {
						uid = "replacement"
					}
					if v.mode == "later-generation" {
						gen++
					}
					out = obj{"apiVersion": "apps/v1", "kind": kind, "metadata": obj{"name": "fixture", "namespace": "test", "uid": uid, "generation": gen, "resourceVersion": "12"}, "spec": obj{"replicas": 1, "selector": obj{"matchLabels": obj{"app": "fixture"}}, "template": obj{"spec": obj{"containers": []obj{container}}}}, "status": obj{"observedGeneration": 2, "replicas": 1, "readyReplicas": 1, "updatedReplicas": 1, "availableReplicas": 1, "conditions": []obj{{"type": "Progressing", "status": "True", "reason": "NewReplicaSetAvailable"}}}}
					status := out.(obj)["status"].(obj)
					meta := out.(obj)["metadata"].(obj)
					meta["labels"] = obj{"app.kubernetes.io/managed-by": "Helm"}
					meta["annotations"] = obj{"meta.helm.sh/release-name": "chart", "meta.helm.sh/release-namespace": "test", "releasetracker.io/deployment-id": "5853"}
					if v.mode == "deadline" {
						status["conditions"] = []obj{{"type": "Progressing", "status": "False", "reason": "ProgressDeadlineExceeded"}}
					}
					if strings.HasPrefix(v.mode, "pull-") {
						status["readyReplicas"] = 0
						status["availableReplicas"] = 0
						out.(obj)["spec"].(obj)["strategy"] = obj{"type": "Recreate"}
					}
					status["currentRevision"] = "r2"
					status["updateRevision"] = "r2"
					for _, key := range []string{"desiredNumberScheduled", "updatedNumberScheduled", "numberReady", "numberAvailable"} {
						status[key] = 1
					}
				case strings.HasSuffix(r.URL.Path, "/replicasets"):
					if kind != "Deployment" {
						t.Error("unexpected ReplicaSet request")
					}
					id := "target"
					if v.mode == "foreign-rs" {
						id = "foreign"
					}
					out = obj{"metadata": obj{}, "items": []obj{{"metadata": obj{"uid": "rs", "namespace": "test", "ownerReferences": owner("Deployment", id)}}}}
				case strings.HasSuffix(r.URL.Path, "/pods"):
					if v.mode == "pull-denied" {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					rs := "rs"
					if v.mode == "foreign-pod" || v.mode == "pull-foreign" {
						rs = "different"
					}
					parent := "ReplicaSet"
					if kind != "Deployment" {
						parent = kind
						rs = "target"
						if strings.HasSuffix(v.mode, "foreign") {
							rs = "other"
						}
					}
					created := now
					if v.mode == "old-pod" || v.mode == "pull-old" {
						created = now.Add(-time.Hour)
					}
					id := "nginx@" + dig
					if strings.HasSuffix(v.mode, "member") || strings.HasSuffix(v.mode, "503") || strings.HasSuffix(v.mode, "mismatch") {
						id = "docker-pullable://nginx@sha256:" + strings.Repeat("2", 64)
					}
					if v.mode == "tag-only-id" {
						id = image
					}
					if v.mode == "wrong-digest" {
						id = "nginx@sha256:other"
					}
					status := obj{"name": "web", "imageID": id, "ready": true, "restartCount": 0}
					if strings.HasPrefix(v.mode, "pull-") {
						msg := "failed to resolve reference: blob unknown (fixture-private)"
						if v.mode == "pull-auth" {
							msg = "unauthorized: fixture-private"
						}
						status["state"] = obj{"waiting": obj{"reason": "ErrImagePull", "message": msg}}
						if v.mode == "pull-sidecar" {
							status["name"] = "unknown"
						}
						if v.mode == "pull-oom" {
							status["state"] = obj{"terminated": obj{"reason": "OOMKilled"}}
						}
					}
					if v.mode == "missing-restarts" {
						delete(status, "restartCount")
					}
					meta := obj{}
					if v.mode == "ambiguous-list" || v.mode == "pull-incomplete" {
						meta["continue"] = "more"
					}
					ready := "True"
					if v.mode == "not-ready" {
						ready = "False"
					}
					out = obj{"metadata": meta, "items": []obj{{"metadata": obj{"uid": "pod", "namespace": "test", "creationTimestamp": created.Format(time.RFC3339), "ownerReferences": owner(parent, rs)}, "spec": obj{"containers": []obj{container}}, "status": obj{"phase": "Running", "conditions": []obj{{"type": "Ready", "status": ready}}, "containerStatuses": []obj{status}}}}}
				default:
					t.Error("unexpected path")
					w.WriteHeader(404)
					return
				}
				if !strings.HasSuffix(r.URL.Path, "/fixture") && (r.URL.Query().Get("limit") != "101" || r.URL.Query().Get("labelSelector") != "app=fixture") {
					t.Error("unbounded list")
				}
				json.NewEncoder(w).Encode(out)
			}))
			defer srv.Close()
			m := kubeMaterial(t, srv, "a", "")
			m.Config["namespace"] = "test"
			k, e := NewKubernetes(m)
			if e != nil {
				t.Fatal(e)
			}
			defer k.Close()
			if v.mode == "matched" || v.mode == "pull-blob" || v.mode == "not-ready" {
				row := obj{"kind": kind, "containers": []any{obj{"name": "web", "image": image}}}
				for _, marker := range []string{"5853", "wrong"} {
					got, err := k.HelmWorkloadReadiness(t.Context(), "test", "chart", obj{kind + "/fixture": row}, marker)
					want := v.outcome
					if marker == "wrong" {
						want = "superseded"
					}
					if err != nil || got["outcome"] != want || got["services"].([]any)[0].(obj)["service"] != kind+"/fixture" {
						t.Fatalf("receipt marker %s: %v %v", marker, got, err)
					}
					if want == "pending" && got["services"].([]any)[0].(obj)["replicas"] != 1 {
						t.Fatal(got)
					}
				}
			}
			if v.mode == "matched" {
				for _, tc := range []struct{ release, uid, image, want string }{
					{"chart", "target", image, "healthy"},
					{"other", "target", image, "superseded"},
					{"chart", "replacement", image, "superseded"},
					{"chart", "target", "nginx:old", "superseded"},
					{"chart", "", image, "unsupported"},
				} {
					workloads := obj{"Deployment/fixture": obj{"kind": kind, "metadata": obj{"uid": tc.uid, "generation": json.Number("1")}, "containers": []any{obj{"name": "web", "image": tc.image}}}}
					got, err := k.HelmWorkloadReadiness(t.Context(), "test", tc.release, workloads, "")
					if err != nil || got["outcome"] != tc.want {
						t.Fatalf("legacy Helm %+v: %v %v", tc, got, err)
					}
				}
			}
			gen := json.Number("2")
			target := obj{"kind": "kubernetes_workload", "submitted_images": obj{"web": image}, "workloads": obj{kind + "/fixture": obj{"metadata": obj{"uid": "target", "generation": gen}}}}
			digests := obj{"web": dig}
			if v.mode == "matched" || v.mode == "later-generation" || v.mode == "wrong-digest" {
				target["workloads"].(obj)[kind+"/fixture"].(obj)["template_fingerprint"] = strings.Repeat("a", 64)
			}
			if v.mode == "no-proof" {
				delete(digests, "web")
			}
			base := obj{"workloads": obj{kind + "/fixture": obj{"metadata": obj{"uid": "target", "generation": json.Number("1")}}}}
			serviceImage := image
			if v.mode == "other-target" {
				serviceImage = "different"
			}
			if v.mode == "lost-baseline" {
				base = nil
			}
			verify := func(_ context.Context, id int64, ref, pinned, actual string) string {
				if id != 7 || ref != image || pinned != dig || actual != "sha256:"+strings.Repeat("2", 64) {
					t.Fatal("wrong binding or immutable coordinate")
				}
				switch {
				case strings.HasSuffix(v.mode, "member"):
					return "confirmed"
				case strings.HasSuffix(v.mode, "503"):
					return "unknown"
				case strings.HasSuffix(v.mode, "mismatch"):
					return "mismatch"
				default:
					t.Fatal("unexpected registry lookup")
					return ""
				}
			}
			res, e := k.DeploymentReadiness(verify)(t.Context(), obj{"health_check": obj{"strategy": "none"}, "service_bindings": []any{obj{"service": "web", "tracker_source_id": json.Number("7")}}, "target_ref": obj{"kind": kind, "namespace": "test", "name": "fixture"}}, obj{"submitted_at": json.Number(strconv.FormatInt(now.Unix(), 10)), "target": target, "target_digests": digests, "baseline": base, "services": []any{obj{"service": "web", "to_version": serviceImage}}})
			if strings.HasPrefix(v.mode, "pull-") {
				raw, _ := json.Marshal(res)
				if strings.Contains(string(raw), "fixture-private") || (res["retryable_pull"] == true) != (v.mode == "pull-blob") || (res["service_interruption_risk"] == true) != (v.mode == "pull-blob") || v.mode == "pull-auth" && res["message"] != "invalid_image" || v.mode == "pull-oom" && res["message"] != "oom_killed" {
					t.Fatal(res)
				}
			}
			if e != nil || res["outcome"] != v.outcome {
				t.Fatal(e, res)
			}
		})
	}
}
