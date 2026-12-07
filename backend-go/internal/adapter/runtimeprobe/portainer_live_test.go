package runtimeprobe

import (
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOwnedPortainerNative(t *testing.T) {
	dir := os.Getenv("RT_PORTAINER_DIR")
	if dir == "" {
		t.Skip("requires dedicated nested Portainer")
	}
	if filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") || os.Getenv("RT_RUN_REAL_PORTAINER_TESTS") != "1" {
		t.Fatal("invalid scope")
	}
	b, e := os.ReadFile(filepath.Join(dir, "fixture.json"))
	if e != nil {
		t.Fatal(e)
	}
	var v struct {
		Base, Key       string
		Targets         []map[string]any
		Endpoint, Stack int64
		Expected        StackEvidence
		NativeHash      string `json:"native_hash"`
		OverrideHash    string `json:"override_hash"`
	}
	if json.Unmarshal(b, &v) != nil || len(v.Expected.Services) != 2 {
		t.Fatal("invalid fixture")
	}
	u, e := url.Parse(v.Base)
	if e != nil || u.Hostname() != "127.0.0.1" || u.Scheme != "http" || u.Port() == "" {
		t.Fatal("fixture must be loopback")
	}
	p, e := NewPortainer(runtimeconn.Material{Kind: "portainer", Config: map[string]any{"base_url": v.Base, "endpoint_id": v.Endpoint}, Secrets: map[string]any{"api_key": v.Key}})
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	targets, e := p.StackTargets(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	wireTargets, e := json.Marshal(targets)
	var actual []map[string]any
	if e != nil || json.Unmarshal(wireTargets, &actual) != nil || len(actual) != 1 || !reflect.DeepEqual(actual, v.Targets) {
		t.Fatal("live Stack target listing differs from Python adapter")
	}
	t.Log("dedicated Portainer Stack: matched declared services, images and target identity before writes")
	ref := StackRef{v.Endpoint, v.Stack, "rt-owned-stack"}
	part, e := p.ReviewStackImages(t.Context(), ref, map[string]string{"api": v.Expected.Services["worker"].Image})
	if e != nil {
		t.Fatal(e)
	}
	denied := func(context.Context) error { t.Fatal("partial Stack write reached checkpoint"); return nil }
	if e = part.SubmitImages(t.Context(), v.Expected, denied); e != ErrUnselectedStackPull {
		t.Fatal(e)
	}
	plan, e := p.ReviewStackImages(t.Context(), ref, map[string]string{"api": v.Expected.Services["worker"].Image, "worker": v.Expected.Services["api"].Image})
	if e != nil || strings.Join(plan.changed, ",") != "api,worker" {
		t.Fatal("live file review", e)
	}
	wire, e := p.CaptureRecoverySnapshot(t.Context(), ref)
	if e != nil {
		t.Fatal("capture recovery snapshot", e)
	}
	if e = os.WriteFile(filepath.Join(dir, "go-stack-snapshot.json"), wire, 0600); e != nil {
		t.Fatal(e)
	}
	capture, e := plan.captureConfiguration(t.Context())
	if e != nil {
		t.Fatal("native configuration capture", e)
	}
	got := capture.evidence
	native, e := deployplan.ProtectedState([]byte("fixture-only"), capture.live)
	if e != nil || native != v.NativeHash {
		t.Fatal("live native configuration differs", e)
	}
	overrides, e := deployplan.ProtectedState([]byte("fixture-only"), capture.overrides)
	if e != nil || overrides != v.OverrideHash {
		t.Fatal("native overrides differ", e)
	}
	if e != nil || !reflect.DeepEqual(got, v.Expected) {
		t.Fatal("native service/immutable image/engine evidence differs", e)
	}
	if e = plan.VerifyLocalImages(t.Context(), got); e != nil {
		t.Fatal("native image alias preflight", e)
	}
	count := 0
	gate := func(context.Context) error { count++; return nil }
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	if e = plan.SubmitImages(ctx, got, gate); e != nil {
		t.Fatal("stack update", e)
	}
	want := StackEvidence{Schema: 1, Engine: got.Engine, Services: maps.Clone(got.Services)}
	want.Services["api"], want.Services["worker"] = got.Services["worker"], got.Services["api"]
	if e = plan.WaitNative(ctx, want); e != nil {
		t.Fatal("update acknowledged but native evidence not ready", e)
	}
	current, e := p.ReviewStackImages(ctx, plan.ref, nil)
	if e != nil {
		t.Fatal(e)
	}
	restored, e := os.ReadFile(filepath.Join(dir, "go-stack-snapshot.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = current.RestoreSnapshot(ctx, restored, []string{"api"}, want, denied); e != ErrUnselectedStackPull {
		t.Fatal("partial restore", e)
	}
	if e = current.RestoreSnapshot(ctx, restored, []string{"api", "worker"}, want, gate); e != nil {
		t.Fatal("stack rollback", e)
	}
	if e = plan.WaitRestored(ctx, got); e != nil || count != 2 {
		t.Fatal("rollback not verified", e)
	}
	t.Log("dedicated Portainer Stack: updated and restored both native image IDs; one PUT per operation")
}
