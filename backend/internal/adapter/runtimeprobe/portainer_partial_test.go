package runtimeprobe

import (
	"context"
	"strings"
	"testing"
)

func TestStackWriteScopeIncludesSelectedUnchangedService(t *testing.T) {
	const raw = "services: {api: {image: 'alpine:1'}, worker: {image: 'alpine:2'}}"
	plan, err := stackImages(raw, map[string]string{"api": "alpine:2", "worker": "alpine:2"})
	if err != nil || len(plan.changed) != 1 || plan.changed[0] != "api" {
		t.Fatalf("expected only api to need an image change: %v", err)
	}
	if err := plan.requireWholeStack(); err != nil {
		t.Fatalf("both services were selected: %v", err)
	}
}

func TestStackOwnershipLabels(t *testing.T) {
	const raw = "services: {api: {image: 'alpine:1', labels: ['retained=a=b', empty]}, worker: {image: 'alpine:2', labels: {existing: keep}}}"
	owner := map[string]string{"releasetracker.io/managed-by": "installation", "releasetracker.io/target-id": "target", "releasetracker.io/schema": "1", "releasetracker.io/deployment-id": "42"}
	plan, err := stackImages(raw, map[string]string{"api": "alpine:2", "worker": "alpine:2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.markDeployment(owner); err != nil || plan.original != raw {
		t.Fatal("snapshot source changed or marking failed", err)
	}
	doc, err := stackDocument(plan.patched)
	if err != nil {
		t.Fatal(err)
	}
	for name, item := range obj(doc["services"]) {
		labels := obj(obj(item)["labels"])
		for k, v := range owner {
			if labels[k] != v {
				t.Fatal("missing owner label", name, k)
			}
		}
		if (name == "api" && (labels["retained"] != "a=b" || labels["empty"] != "")) || (name == "worker" && labels["existing"] != "keep") {
			t.Fatal("existing labels changed", name)
		}
	}
}

func TestPartialStackPullGuard(t *testing.T) {
	for _, alias := range []string{"nginx:1", "nginx:latest", "nginx", "nginx@sha256:bad", "nginx@sha256:" + strings.Repeat("a", 64)} {
		s, e := stackImages("services: {selected: {image: 'alpine:1'}, held: {image: '"+alias+"'}}", map[string]string{"selected": "alpine:2"})
		if e != nil {
			t.Fatal(e)
		}
		s.client = &Portainer{}
		wire, err := s.snapshotBytes(StackEvidence{1, "fixture", map[string]StackServiceEvidence{}})
		if err != nil {
			t.Fatal(err)
		}
		if e = s.RestoreSnapshot(t.Context(), wire, []string{"selected"}, StackEvidence{}, func(context.Context) error { t.Fatal("restore reached write boundary"); return nil }); e != ErrUnselectedStackPull {
			t.Fatal("partial restore", e)
		}
		if e = s.SubmitImages(t.Context(), StackEvidence{}, func(context.Context) error { t.Fatal("reached write boundary"); return nil }); e != ErrUnselectedStackPull {
			t.Fatal(alias, e)
		}
	}
	s, e := stackImages("services: {selected: {image: 'alpine:1'}, held: {image: 'nginx@sha256:"+strings.Repeat("1", 64)+"'}}", nil)
	if e != nil {
		t.Fatal(e)
	}
	s.client = &Portainer{}
	if e = s.SubmitImages(t.Context(), StackEvidence{}, func(context.Context) error { t.Fatal("no-op wrote"); return nil }); e != nil {
		t.Fatal(e)
	}
}
