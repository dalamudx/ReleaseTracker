package runtimeprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestWorkloadAdmissionSnapshot(t *testing.T) {
	var exported []map[string]any
	defer func() {
		if path := os.Getenv("RT_KUBE_SNAPSHOT_EXPORT"); path != "" {
			b, e := json.Marshal(exported)
			if e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(path, b, 0600); e != nil {
				t.Fatal(e)
			}
		}
	}()
	for _, kind := range []string{"Deployment", "StatefulSet", "DaemonSet"} {
		scenarios := []string{"ready", "pinned", "wrong-revision", "foreign-pod", "missing-list-version", "truncated-list", "changed-workload", "duplicate-pods", "unready", "invalid-revision-owner"}
		if kind == "DaemonSet" {
			scenarios = append(scenarios, "malformed-owned-revision")
		}
		for _, scenario := range scenarios {
			t.Run(kind+"/"+scenario, func(t *testing.T) {
				type object = map[string]any
				pin := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
				image := "docker.io/library/nginx:1.27"
				if scenario == "pinned" {
					image = pin
				}
				owner := func(kind, uid string) []object {
					return []object{{"apiVersion": "apps/v1", "name": "fixture", "kind": kind, "uid": uid, "controller": true}}
				}
				container := object{"name": "web", "image": image}
				template := object{"metadata": object{"labels": object{"app": "fixture"}}, "spec": object{"containers": []object{container}}}
				spec := object{"replicas": 1, "selector": object{"matchLabels": object{"app": "fixture"}}, "template": template}
				if kind == "DaemonSet" {
					delete(spec, "replicas")
				}
				meta := object{"name": "fixture", "namespace": "test", "uid": "workload", "resourceVersion": "1", "generation": 1, "annotations": object{"deployment.kubernetes.io/revision": "2"}}
				status := object{"observedGeneration": 1, "replicas": 1, "readyReplicas": 1, "updatedReplicas": 1, "availableReplicas": 1, "currentRevision": "fixture-r2", "updateRevision": "fixture-r2", "conditions": []object{{"type": "Progressing", "status": "True", "reason": "NewReplicaSetAvailable"}}, "desiredNumberScheduled": 1, "updatedNumberScheduled": 1, "numberReady": 1, "numberAvailable": 1}
				if kind == "StatefulSet" {
					spec["serviceName"] = "fixture"
				}
				status["currentNumberScheduled"], status["numberMisscheduled"] = 1, 0
				live := object{"apiVersion": "apps/v1", "kind": kind, "metadata": meta, "spec": spec, "status": status}
				revision := object{"metadata": object{"namespace": "test", "name": "fixture-r2", "uid": "revision", "ownerReferences": owner(kind, "workload")}, "data": object{"spec": object{"template": template}}}
				revision["revision"] = 2
				if scenario == "invalid-revision-owner" {
					obj(revision["metadata"])["ownerReferences"] = owner(kind, "foreign")
				}
				parent, parentUID, hashLabel, hash := "ReplicaSet", "rs", "pod-template-hash", "r2"
				if kind != "Deployment" {
					parent, parentUID, hashLabel = kind, "workload", "controller-revision-hash"
				}
				if kind == "StatefulSet" {
					hash = "fixture-r2"
				}
				if scenario == "wrong-revision" {
					hash = "old"
				}
				if scenario == "foreign-pod" {
					parentUID = "foreign"
				}
				pod := object{"metadata": object{"namespace": "test", "name": "fixture-0", "uid": "pod", "resourceVersion": "3", "labels": object{hashLabel: hash}, "ownerReferences": owner(parent, parentUID)}, "spec": object{"containers": []object{container}, "nodeName": "node"}, "status": object{"phase": "Running", "conditions": []object{{"type": "Ready", "status": "True"}}, "containerStatuses": []object{{"name": "web", "ready": scenario != "unready", "state": object{"running": object{}}, "imageID": pin}}}}
				statusRow := pod["status"].(object)["containerStatuses"].([]object)[0]
				statusRow["image"], statusRow["restartCount"] = image, 0
				responses := []json.RawMessage{}
				reads, lists := 0, 0
				srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != "GET" {
						t.Error("unexpected mutation", r.Method)
						w.WriteHeader(405)
						return
					}
					var out any
					switch {
					case strings.HasSuffix(r.URL.Path, "/fixture"):
						reads++
						if reads == 2 && scenario == "changed-workload" {
							meta["resourceVersion"] = "2"
						}
						out = live
					case strings.HasSuffix(r.URL.Path, "/controllerrevisions/fixture-r2"):
						out = revision
					default:
						lists++
						if r.URL.Query().Get("limit") != "128" || r.URL.Query().Get("labelSelector") != "app=fixture" {
							t.Error("unbounded list", r.URL)
						}
						listMeta := object{"resourceVersion": "3"}
						if scenario == "missing-list-version" {
							delete(listMeta, "resourceVersion")
						}
						if scenario == "truncated-list" {
							listMeta["continue"] = "more"
						}
						var rows []object
						switch {
						case strings.HasSuffix(r.URL.Path, "/replicasets"):
							uid := "workload"
							if scenario == "invalid-revision-owner" {
								uid = "foreign"
							}
							rows = []object{{"metadata": object{"namespace": "test", "uid": "rs", "annotations": object{"deployment.kubernetes.io/revision": "2"}, "labels": object{"pod-template-hash": "r2"}, "ownerReferences": owner(kind, uid)}, "spec": object{"selector": spec["selector"], "template": template}}}
						case strings.HasSuffix(r.URL.Path, "/controllerrevisions"):
							rows = []object{revision}
							if scenario == "malformed-owned-revision" {
								rows = append(rows, object{"metadata": object{"namespace": "test", "name": "fixture-bad", "uid": "bad-revision", "ownerReferences": owner(kind, "workload")}, "revision": 3, "data": object{"spec": object{"template": object{"$patch": "merge"}}}})
							}
						case strings.HasSuffix(r.URL.Path, "/pods"):
							rows = []object{pod}
							if scenario == "duplicate-pods" {
								rows = append(rows, pod)
							}
						default:
							t.Error("unexpected request", r.URL.Path)
							w.WriteHeader(404)
							return
						}
						out = object{"metadata": listMeta, "items": rows}
					}
					raw, err := json.Marshal(out)
					if err != nil {
						t.Error(err)
					}
					responses = append(responses, raw)
					json.NewEncoder(w).Encode(out)
				}))
				defer srv.Close()
				material := kubeMaterial(t, srv, "a", "")
				material.Config["namespace"] = "test"
				k, e := NewKubernetes(material)
				if e != nil {
					t.Fatal(e)
				}
				defer k.Close()
				ref := WorkloadRef{Namespace: "test", Kind: kind, Name: "fixture"}
				snapshot, e := k.WorkloadAdmissionSnapshot(t.Context(), ref)
				srv.Close()
				exported = append(exported, map[string]any{"label": kind + "/" + scenario, "kind": kind, "responses": responses, "snapshot": snapshot})
				accepted := scenario == "ready" || scenario == "pinned"
				if (e == nil) != accepted {
					t.Fatal("unexpected capture result", e)
				}
				if !accepted {
					if snapshot != nil {
						t.Fatal("failed capture leaked partial snapshot")
					}
					return
				}
				artifact := obj(snapshot["artifact_evidence"])
				if scenario == "pinned" {
					if reads != 1 || lists != 0 || artifact["status"] != "not_required" {
						t.Fatal("unexpected pinned proof reads", reads, lists)
					}
					return
				}
				if reads != 2 || artifact["status"] != "verified" || text(artifact["binding"]) == "" {
					t.Fatal("missing recheck or snapshot binding")
				}
				if _, e := projectRecoverySpec(ref, obj(obj(snapshot["workload"])["api_spec"]), obj(obj(snapshot["workload"])["metadata"]), obj(snapshot["containers"]), artifact); e != nil {
					t.Fatal("snapshot cannot be independently validated", e)
				}
			})
		}
	}
}
