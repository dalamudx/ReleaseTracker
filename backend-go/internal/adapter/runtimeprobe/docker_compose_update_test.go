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
	members, err := e.dockerComposeUpdateMembers(ctx, group, bindings)
	if err != nil || len(members) != 2 {
		t.Fatal("selected replicas", err, len(members))
	}
	for i, m := range members {
		if m.service != "api" || m.target != os.Getenv("RT_APPROVED_PIN") || m.pin != m.target || m.snapshot["container_name"] != []string{"review-api-1", "review-api-2"}[i] {
			t.Fatal("incorrect write target")
		}
	}
	bindings["missing"] = b
	if partial, err := e.dockerComposeUpdateMembers(ctx, group, bindings); err == nil || partial != nil {
		t.Fatal("partial group admitted")
	}
	mode := os.Getenv("RT_COMPOSE_REPLACE")
	if mode == "" {
		return
	}
	delete(bindings, "missing")
	owner := map[string]string{"releasetracker.io/managed-by": "fixture", "releasetracker.io/deployment-id": "group-run", "releasetracker.io/target-id": "group-target", "releasetracker.io/schema": "1"}
	receipts := 0
	refused := errors.New("receipt not saved")
	err = e.replaceDockerCompose(ctx, group, bindings, owner, func(context.Context) error { return nil }, func(_ context.Context, old, cid string) error {
		if receipts >= len(members) || members[receipts].snapshot["container_id"] != old || !nativeContainerID.MatchString(cid) || old == cid {
			t.Fatal("wrong receipt identity")
		}
		receipts++
		if receipts == 2 && mode == "reject-second" {
			return refused
		}
		return nil
	})
	if receipts != 2 || mode == "reject-second" && !errors.Is(err, refused) || mode == "success" && err != nil {
		t.Fatal("replacement", receipts, err)
	}
}
