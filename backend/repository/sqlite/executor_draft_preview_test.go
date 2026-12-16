package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/executormgmt"
)

func TestExecutorDraftPreviewBindings(t *testing.T) {
	q, _, _ := runExecutorFixture(t)
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,enabled,config,created_at,updated_at) VALUES(2,'k3s','kubernetes',1,'{}','now','now'),(3,'portainer','portainer',1,'{}','now','now'),(4,'podman','podman',1,'{}','now','now');
INSERT INTO credentials(id,name,type,token,secrets,created_at,updated_at) VALUES(60,'ssh','ssh','','{}','now','now');
INSERT INTO deployment_environments(id,name,type,enabled,credential_id,config,created_at,updated_at) VALUES(5,'jump','ssh',1,60,'{"allow_proxy":true}','now','now'),(6,'ssh','ssh',1,60,'{"proxy_connection_id":5}','now','now')`)
	for _, tc := range []struct {
		kind, mode, service string
		connection          int64
	}{
		{"docker", "container", "", 1}, {"kubernetes", "kubernetes_workload", "worker", 2},
		{"portainer", "portainer_stack", "api", 3}, {"podman", "container", "", 4},
		{"podman", "docker_compose", "worker", 4}, {"ssh", "ssh_compose", "api", 6},
	} {
		t.Run(tc.kind+"/"+tc.mode, func(t *testing.T) {
			cfg := executormgmt.ExecutorInput{
				Name: "unsaved", DeploymentEnvironmentType: tc.kind, DeploymentEnvironmentID: tc.connection,
				ImageSelectionMode: "use_tracker_image_and_tag", ImageReferenceMode: "tag",
				TargetRef: fields{"mode": tc.mode, "enabled_fixture": true}, Enabled: point(false),
			}
			if tc.service == "" {
				cfg.TrackerSourceID, cfg.ChannelName = point(int64(10)), point("stable")
			} else {
				cfg.ServiceBindings = []executormgmt.ServiceBindingInput{{Service: tc.service, TrackerSourceID: 10, ChannelName: "stable"}}
			}
			var existing *int64
			if tc.kind != "ssh" {
				existing = point(int64(1))
			}
			calls := 0
			out, err := q.PreviewExecutorConfiguration(t.Context(), existing, cfg, func(_ context.Context, d ExecutorDraft, key []byte) (deployplan.Evidence, error) {
				calls++
				if d.Material.ID != tc.connection || d.Material.Kind != tc.kind || d.Ref["enabled_fixture"] != true || d.Ref["mode"] != tc.mode || len(d.Bindings) != 1 || len(key) == 0 {
					t.Fatal("did not inspect the unsaved draft")
				}
				if tc.kind == "ssh" && (d.Jump == nil || d.Jump.ID != 5) {
					t.Fatal("missing draft jump connection")
				}
				v := d.Bindings[tc.service]
				image, err := d.Bindings.Resolve(map[string]string{tc.service: "nginx:old"})
				if err != nil || image[tc.service] != "registry.invalid/nginx:1.0" || v.Digest != "sha256:"+strings.Repeat("a", 64) {
					t.Fatal("missing confirmed coordinate or draft image policy", err)
				}
				return deployplan.Evidence{Configuration: fields{"private": "hidden-fixture"}, ConfigurationDiff: fields{"scope": "container_images", "lines": []any{}, "truncated": false}}, nil
			})
			wire, _ := json.Marshal(out)
			if err != nil || calls != 1 || len(out) != 4 || out["mutation_performed"] != false || out["comparison_error"] != nil || out["configuration_diff"] == nil || strings.Contains(string(wire), "hidden-fixture") {
				t.Fatalf("unexpected preview: %s, %v", wire, err)
			}
			if _, err := time.Parse(time.RFC3339Nano, out["checked_at"].(string)); err != nil {
				t.Fatal(err)
			}
		})
	}
	eqQuery(t, q, "1:demo:0:0:0:0:0", `SELECT count(*)||':'||max(name)||':'||(SELECT count(*) FROM executor_service_bindings)||':'||(SELECT count(*) FROM tasks)||':'||(SELECT count(*) FROM deployment_plans)||':'||(SELECT count(*) FROM executor_snapshots)||':'||(SELECT count(*) FROM ssh_compose_ownership) FROM executors`)
}

func TestExecutorDraftPreviewFailure(t *testing.T) {
	q, _, _ := runExecutorFixture(t)
	cfg := executormgmt.ExecutorInput{
		Name: "draft", DeploymentEnvironmentType: "docker", DeploymentEnvironmentID: 1,
		TrackerSourceID: point(int64(10)), ChannelName: point("stable"), TargetRef: fields{"mode": "container"},
	}
	noRead := func(context.Context, ExecutorDraft, []byte) (deployplan.Evidence, error) {
		t.Fatal("invalid or unconfirmed binding reached runtime")
		return deployplan.Evidence{}, nil
	}
	if _, err := q.PreviewExecutorConfiguration(t.Context(), point(int64(99)), cfg, noRead); !errors.Is(err, executormgmt.ErrNotFound) {
		t.Fatal("missing executor not rejected", err)
	}
	bad := cfg
	bad.TrackerSourceID = point(int64(99))
	if _, err := q.PreviewExecutorConfiguration(t.Context(), nil, bad, noRead); !errors.Is(err, executormgmt.ErrInvalidInput) {
		t.Fatal("invalid source not rejected", err)
	}
	for _, drift := range []bool{false, true} {
		out, err := q.PreviewExecutorConfiguration(t.Context(), nil, cfg, func(context.Context, ExecutorDraft, []byte) (deployplan.Evidence, error) {
			if drift {
				execQueue(t, q, `UPDATE deployment_environments SET enabled=0 WHERE id=1`)
				return deployplan.Evidence{ConfigurationDiff: fields{"scope": "container_configuration"}}, nil
			}
			return deployplan.Evidence{}, errors.New("private upstream error with runtime credential")
		})
		wire, _ := json.Marshal(out)
		if err != nil || out["comparison_error"] != "runtime_inspection_failed" || out["configuration_diff"] != nil || out["mutation_performed"] != false || strings.Contains(string(wire), "private upstream") {
			t.Fatalf("unsafe failure response: %s, %v", wire, err)
		}
	}
	execQueue(t, q, `UPDATE deployment_environments SET enabled=1 WHERE id=1; UPDATE source_inventory_scans SET updated_at='changed' WHERE tracker_source_id=10`)
	kube := cfg
	kube.TargetRef = fields{"mode": "docker_compose"}
	kube.ServiceBindings = []executormgmt.ServiceBindingInput{{Service: "api", TrackerSourceID: 10, ChannelName: "stable"}}
	for _, draft := range []executormgmt.ExecutorInput{cfg, kube} {
		out, err := q.PreviewExecutorConfiguration(t.Context(), nil, draft, noRead)
		if err != nil || out["comparison_error"] != "no_deployable_version" || out["configuration_diff"] != nil || out["mutation_performed"] != false {
			t.Fatalf("incorrect missing-version response: %v, %v", out, err)
		}
	}
}

func TestExecutorDraftPreviewHelm(t *testing.T) {
	q, task := seedHelmPreview(t, true, "")
	oldDigest := "sha256:" + strings.Repeat("b", 64)
	execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.chart_version','1.0.0','$.chart_digest',?,'$.chart_revision',2) WHERE id=1`, oldDigest)
	for _, tc := range []struct {
		id      *int64
		release string
		prior   string
	}{
		{point(int64(1)), "fixture", oldDigest}, {point(int64(1)), "rebound", ""}, {nil, "fixture", ""},
	} {
		cfg := executormgmt.ExecutorInput{
			Name: "unsaved-helm", DeploymentEnvironmentType: "kubernetes", DeploymentEnvironmentID: 1,
			TrackerSourceID: point(int64(10)), ChannelName: point("stable"),
			TargetRef: fields{"mode": "helm_release", "namespace": "fixture", "release_name": tc.release, "chart_name": "rt-chart", "chart_digest": "draft-input-is-not-a-receipt"},
		}
		out, err := q.PreviewExecutorConfiguration(t.Context(), tc.id, cfg, func(_ context.Context, d ExecutorDraft, key []byte) (deployplan.Evidence, error) {
			if d.Chart["chart_version"] != "1.1.0" || str(d.Chart["chart_digest"]) != "" || d.Installed.Digest != tc.prior || len(d.Bindings) != 0 {
				t.Fatal("incorrect frozen chart or installed receipt")
			}
			snapshot := fields{"mode": "helm_release", "deployment_environment_type": "kubernetes", "namespace": "fixture", "release_name": tc.release, "chart_name": "rt-chart", "chart_version": "1.0.0", "revision": 2,
				"helm_configuration": fields{"schema": 1, "values": fields{"password": "private-helm-value"}, "manifest": "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: fixture}\n"}}
			return deployplan.HelmAdmissionEvidence(d.Material, d.Ref, snapshot, d.Chart, nil, nil, key)
		})
		wire, _ := json.Marshal(out)
		if err != nil || out["mutation_performed"] != false || out["comparison_error"] != nil || !strings.Contains(string(wire), "/chart_version") || strings.Contains(string(wire), "private-helm-value") {
			t.Fatalf("incorrect chart diff: %s, %v", wire, err)
		}
	}
	eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, task)
	eqQuery(t, q, "0", `SELECT count(*) FROM deployment_plans`)
}
