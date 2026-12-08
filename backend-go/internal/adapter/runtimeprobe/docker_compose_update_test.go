package runtimeprobe

import (
	"context"
	"errors"
	"os"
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
	if err != nil {
		t.Fatal(err)
	}
	b := deployplan.ServiceCoordinate{SourceImage: "example.test/fixture", Tag: "approved", Digest: "sha256:" + strings.Repeat("a", 64), Selection: "use_tracker_image_and_tag", Reference: "digest"}
	bindings := deployplan.BoundServices{"api": b}
	members, err := composeUpdateMembers("podman", group, bindings)
	if err != nil || len(members) != 2 {
		t.Fatal("wrong candidates", err, len(members))
	}
	for i, m := range members {
		if m.service != "api" || m.pin != m.target || m.pin != "example.test/fixture@"+b.Digest || m.snapshot["pod_id"] != os.Getenv("RT_PARENT_POD") || m.snapshot["container_name"] != []string{"api-1", "api-2"}[i] {
			t.Fatal("incorrect member, pod or image")
		}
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
