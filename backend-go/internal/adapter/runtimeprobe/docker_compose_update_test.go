package runtimeprobe

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/compat/testfixture"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

func TestDedicatedDockerComposeSelectedMembers(t *testing.T) {
	dir := os.Getenv("RT_DOCKER_UPDATE_DIR")
	if dir == "" {
		t.Skip("requires dedicated DinD")
	}
	ctx := t.Context()
	e, err := NewEngine(dedicatedDockerMaterial(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ref := map[string]any{"mode": "docker_compose", "project": "review-group"}
	group, err := e.composeReview(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	repo, digest, ok := strings.Cut(os.Getenv("RT_APPROVED_PIN"), "@")
	if !ok {
		t.Fatal("missing approved pin")
	}
	b := deployplan.ServiceCoordinate{SourceImage: repo, Tag: "approved", Digest: digest, Selection: "use_tracker_image_and_tag", Reference: "digest"}
	bindings := deployplan.BoundServices{"api": b}
	members, err := composeUpdateMembers("docker", group, bindings)
	if err != nil || len(members) != 2 {
		t.Fatal("selected replicas", err, len(members))
	}
	for i, m := range members {
		if m.service != "api" || m.target != os.Getenv("RT_APPROVED_PIN") || m.pin != m.target || m.snapshot["container_name"] != []string{"review-api-1", "review-api-2"}[i] {
			t.Fatal("incorrect write target")
		}
	}
	bindings["missing"] = b
	if partial, err := composeUpdateMembers("docker", group, bindings); err == nil || partial != nil {
		t.Fatal("partial group admitted")
	}
	mode := os.Getenv("RT_COMPOSE_REPLACE")
	if mode == "" {
		return
	}
	delete(bindings, "missing")
	owner := map[string]string{"releasetracker.io/managed-by": "fixture", "releasetracker.io/deployment-id": "group-run", "releasetracker.io/target-id": "group-target", "releasetracker.io/schema": "1"}
	if mode == "deny" {
		denied := errors.New("write not authorized")
		err := SubmitDockerCompose(ctx, dedicatedDockerMaterial(t, dir), ref, []byte("fixture"), bindings, owner, func(context.Context, deployplan.Evidence, map[string]any, map[string]any) error { return denied }, func(context.Context, string, string) error { t.Fatal("unexpected candidate"); return nil })
		if !errors.Is(err, denied) {
			t.Fatal("checkpoint refusal", err)
		}
		return
	}
	receipts := 0
	refused := errors.New("receipt not saved")
	permits := 0
	err = SubmitDockerCompose(ctx, dedicatedDockerMaterial(t, dir), ref, []byte("fixture"), bindings, owner, func(_ context.Context, ev deployplan.Evidence, snap, base map[string]any) error {
		permits++
		if ev.Recovery != "compose_config" || len(snap["snapshots"].([]any)) != 3 || len(obj(base["containers"])) != 2 {
			t.Fatal("wrong checkpoint")
		}
		return nil
	}, func(_ context.Context, old, cid string) error {
		if receipts >= len(members) || members[receipts].snapshot["container_id"] != old || !nativeContainerID.MatchString(cid) || old == cid {
			t.Fatal("wrong receipt identity")
		}
		receipts++
		if receipts == 2 && mode == "reject-second" {
			return refused
		}
		return nil
	})
	if permits == 0 {
		t.Fatal("missing checkpoint")
	}
	if receipts != 2 || mode == "reject-second" && !errors.Is(err, refused) || mode == "success" && err != nil {
		t.Fatal("replacement", receipts, err)
	}
}

func TestRootlessPodmanComposeSelectedMembers(t *testing.T) {
	if os.Getenv("RT_ENGINE_KIND") != "podman" || os.Getenv("RT_ENGINE_TARGET_DIR") == "" {
		t.Skip("requires dedicated rootless pod")
	}
	e := dedicatedEngine(t)
	group, err := e.composeReview(t.Context(), map[string]any{"mode": "docker_compose", "project": "review"})
	if os.Getenv("RT_PODMAN_MIXED_REFS") == "1" {
		if !errors.Is(err, ErrResponse) || group != nil {
			t.Fatal("accepted inconsistent configured images in one service", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	host, digest := testfixture.RootlessRegistry(t)
	pin := host + "/fixture@" + digest
	iid, err := e.pullPodmanUpdateImage(t.Context(), pin, func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	b := deployplan.ServiceCoordinate{SourceImage: host + "/fixture", Tag: "approved", Digest: digest, Selection: "use_tracker_image_and_tag", Reference: "digest"}
	bindings := deployplan.BoundServices{"api": b}
	members, err := composeUpdateMembers("podman", group, bindings)
	if err != nil || len(members) != 2 {
		t.Fatal("wrong candidates", err, len(members))
	}
	for i, m := range members {
		if m.service != "api" || m.pin != m.target || m.pin != pin || m.snapshot["pod_id"] != os.Getenv("RT_PARENT_POD") || m.snapshot["container_name"] != []string{"api-1", "api-2"}[i] {
			t.Fatal("incorrect member, pod or image")
		}
	}
	bad := maps.Clone(members[0].snapshot)
	cfg := maps.Clone(obj(bad["create_config"]))
	bad["create_config"] = cfg
	cfg["ipc_mode"] = "container:" + strings.Repeat("d", 64)
	if body, err := e.podmanUpdateCreate(t.Context(), bad, pin, iid); err == nil || body != nil {
		t.Fatal("accepted changed IPC dependency")
	}
	if mode := os.Getenv("RT_PODMAN_GROUP_REPLACE"); mode != "" {
		owner := map[string]string{"releasetracker.io/target-id": "group", "releasetracker.io/schema": "1", "releasetracker.io/managed-by": "fixture", "releasetracker.io/deployment-id": "group-update"}
		markers := map[string]any{}
		for k, v := range owner {
			if k != "releasetracker.io/deployment-id" {
				markers[k] = v
			}
		}
		denied := errors.New("refused second receipt")
		for i, m := range members {
			snap := m.snapshot
			labels := obj(obj(snap["create_config"])["labels"])
			name := text(snap["container_name"])
			member := map[string]any{"container_id": snap["container_id"], "name": name, "project": "review", "service": "api", "replica": labels["com.docker.compose.container-number"], "markers": markers, "marker_state": "approved_unmanaged"}
			id, err := e.replacePodmanUpdate(t.Context(), snap, member, m.target, m.pin, iid, owner, func(context.Context) error { return nil }, func(_ context.Context, id string) error {
				if err := os.WriteFile(filepath.Join(os.Getenv("RT_ENGINE_TARGET_DIR"), name+".receipt"), []byte(id), 0600); err != nil {
					return err
				}
				if mode == "reject-second" && i == 1 {
					return denied
				}
				return nil
			})
			if mode == "reject-second" && i == 1 {
				if !errors.Is(err, denied) || id != "" {
					t.Fatal("receipt rejection did not block cutover", err)
				}
				return
			}
			if err != nil || !nativeContainerID.MatchString(id) {
				t.Fatal("replace", name, err)
			}
			if mode == "restore" || mode == "restore-reject-second" {
				inspect, err := e.inspectContainer(t.Context(), map[string]any{"mode": "container", "container_id": id})
				if err != nil {
					t.Fatal(err)
				}
				image, err := e.containerImage(t.Context(), inspect)
				if err != nil {
					t.Fatal(err)
				}
				current, err := e.podmanReplacementReview(t.Context(), inspect, image, snap)
				if err != nil {
					t.Fatal(err)
				}
				now := maps.Clone(member)
				now["container_id"], now["marker_state"] = id, "managed"
				restored, err := e.restorePodmanReplica(t.Context(), current, snap, now, member, func(context.Context) error { return nil }, func(_ context.Context, cid string) error {
					if err := os.WriteFile(filepath.Join(os.Getenv("RT_ENGINE_TARGET_DIR"), name+".restore"), []byte(cid), 0600); err != nil {
						return err
					}
					if i == 1 && mode == "restore-reject-second" {
						return denied
					}
					return nil
				})
				if i == 1 && mode == "restore-reject-second" {
					if !errors.Is(err, denied) || restored != "" {
						t.Fatal("unpersisted restoration", err)
					}
					return
				}
				if err != nil || !nativeContainerID.MatchString(restored) {
					t.Fatal("restore replica", name, err)
				}
			}
		}
		return
	}
	body, err := e.podmanUpdateCreate(t.Context(), members[0].snapshot, pin, iid)
	if err != nil {
		t.Fatal("pod member create spec", err)
	}
	if os.Getenv("RT_PODMAN_GROUP_VOLUMES") == "1" {
		missing := maps.Clone(members[0].snapshot)
		cfg := maps.Clone(obj(missing["create_config"]))
		missing["create_config"] = cfg
		cfg["volumes"] = map[string]any{"missing-fixture-volume": map[string]any{"bind": "/fixture", "mode": "ro"}}
		if b, e := e.podmanUpdateCreate(t.Context(), missing, pin, iid); e == nil || b != nil {
			t.Fatal("accepted missing named volume")
		}
	}
	body["name"], body["image"] = "review-candidate", pin
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(os.Getenv("RT_ENGINE_TARGET_DIR"), "pod-create.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	bindings["worker"] = b
	if partial, e := composeUpdateMembers("podman", group, bindings); e == nil || partial != nil {
		t.Fatal("authorized non-pod service")
	}
	delete(bindings, "worker")
	row := obj(group["snapshots"].([]any)[2])
	row["pod_id"] = strings.Repeat("b", 64)
	obj(row["pod_relation_payload"])["pod_id"] = row["pod_id"]
	if partial, e := composeUpdateMembers("podman", group, bindings); e == nil || partial != nil {
		t.Fatal("authorized multiple parent pods")
	}
}
