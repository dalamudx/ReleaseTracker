package helmrelease

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestArtifactProof(t *testing.T) {
	s := Snapshot{Facts: facts{RecordUID: "record", Version: "2", Revision: 3, Status: "deployed"}}
	digest := fmt.Sprintf("sha256:%064d", 1)
	for _, x := range []struct {
		rev  int
		want bool
	}{{3, true}, {1, false}, {0, false}} {
		if s.At("2", digest, Artifact{RecordUID: "record", Version: "2", Digest: digest, Revision: x.rev}) != x.want {
			t.Fatal("revision-bound artifact proof")
		}
	}
}
func TestRecreatedRelease(t *testing.T) {
	ns, dir := os.Getenv("RT_HELM_NS"), os.Getenv("RT_HELM_DIR")
	if ns == "" {
		t.Skip("requires recreated Helm fixture")
	}
	if os.Getenv("RT_RUN_HELM_ACCEPTANCE") != "1" || filepath.Dir(dir) != "/data/temp" || !regexp.MustCompile(`^rt-helm-[a-f0-9]{24}$`).MatchString(ns) {
		t.Fatal("invalid fixture scope")
	}
	b, e := os.ReadFile(filepath.Join(dir, "accepted-artifact.json"))
	var previous Artifact
	if e != nil || json.Unmarshal(b, &previous) != nil || previous.Revision != 2 || previous.RecordUID == "" {
		t.Fatal("missing prior receipt")
	}
	raw, e := os.ReadFile(filepath.Join(dir, "bound.json"))
	if e != nil {
		t.Fatal(e)
	}
	r, e := Open(runtimeconn.Material{Kind: "kubernetes", Config: map[string]any{"namespace": ns}, Secrets: map[string]any{"kubeconfig": string(raw)}}, Target{ns, "fixture", "rt-chart"})
	if e != nil {
		t.Fatal(e)
	}
	live, e := r.Snapshot(t.Context())
	if e != nil || live.Facts.Version != previous.Version || live.Facts.Revision != 2 || live.Facts.RecordUID == previous.RecordUID || live.At(previous.Version, previous.Digest, previous) {
		t.Fatal("reused revision counted as old installation", e)
	}
	old := previous
	old.RecordUID = ""
	if _, wrote, e := r.Upgrade(t.Context(), live, previous, nil, old, func(context.Context, Snapshot) error {
		t.Fatal("unknown historical evidence authorized an upgrade")
		return nil
	}); wrote || e != ErrLegacyArtifact {
		t.Fatal("unverified 1.1.19 receipt accepted", e)
	}
	t.Logf("same chart version %s and revision 2, different native record UID; old digest is not installed evidence", previous.Version)
}
func TestDedicatedRelease(t *testing.T) {
	ns := os.Getenv("RT_HELM_NS")
	if ns == "" {
		t.Skip("requires isolated Helm release")
	}
	dir := os.Getenv("RT_HELM_DIR")
	if os.Getenv("RT_RUN_HELM_ACCEPTANCE") != "1" || filepath.Dir(dir) != "/data/temp" || !regexp.MustCompile(`^rt-helm-[a-f0-9]{24}$`).MatchString(ns) {
		t.Fatal("invalid fixture scope")
	}
	raw, e := os.ReadFile(filepath.Join(dir, "bound.json"))
	if e != nil {
		t.Fatal(e)
	}
	r, e := Open(runtimeconn.Material{Kind: "kubernetes", Config: map[string]any{"namespace": ns}, Secrets: map[string]any{"kubeconfig": string(raw)}}, Target{ns, "fixture", "rt-chart"})
	if e != nil {
		t.Fatal(e)
	}
	ctx := t.Context()
	before, e := r.Snapshot(ctx)
	if e != nil || before.Facts.Version != "1.0.0" || before.Facts.Revision != 1 || before.Values["setting"] != "operator" {
		t.Fatal("initial release", e)
	}
	md := DiscoveryMetadata(ctx, r.m, ns, "fixture")
	if md["chart_name"] != "rt-chart" || md["chart_version"] != "1.0.0" {
		t.Fatal("target discovery did not read the installed chart metadata")
	}
	checkLiveHelmAdmission(t, r, before, Artifact{})
	archive, e := os.ReadFile(filepath.Join(dir, "rt-chart-1.1.0.tgz"))
	if e != nil {
		t.Fatal(e)
	}
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(archive))
	next := Artifact{Version: "1.1.0", Digest: digest}
	calls := 0
	allow := func(context.Context, Snapshot) error { calls++; return nil }
	refuse := errors.New("fixture approval refused")
	if _, sent, e := r.Upgrade(ctx, before, next, archive, Artifact{}, func(context.Context, Snapshot) error { return refuse }); sent || e != refuse {
		t.Fatal("write without approval", e)
	}
	if _, sent, e := r.Upgrade(ctx, before, next, append(archive, 1), Artifact{}, allow); sent || e != errDigest {
		t.Fatal("archive substitution")
	}
	after, sent, e := r.Upgrade(ctx, before, next, archive, Artifact{}, allow)
	if !sent || e != nil || after.Facts.Revision != 2 || calls != 1 {
		t.Fatal("upgrade", calls, sent, e)
	}
	next.Revision = 2
	if _, wrote, e := r.Upgrade(ctx, after, next, nil, next, allow); e != ErrLegacyArtifact || wrote || calls != 1 {
		t.Fatal("unproven legacy receipt automatically adopted or reapplied", e)
	}
	next.RecordUID = after.Facts.RecordUID
	checkLiveHelmAdmission(t, r, after, next)
	raw, e = json.Marshal(next)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "accepted-artifact.json"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, sent, e = r.Upgrade(ctx, after, next, nil, next, allow); sent || e != nil || calls != 1 {
		t.Fatal("unchanged artifact created revision", e)
	}
	changed := before
	changed.Values = map[string]any{"setting": "other"}
	if _, e = r.Rollback(ctx, after, changed, allow); e != errChanged || calls != 1 {
		t.Fatal("different saved values accepted", e)
	}
	out, e := r.Rollback(ctx, after, before, allow)
	if e != nil || out.Facts.Revision != 3 || calls != 2 {
		t.Fatal("rollback", e)
	}
	t.Logf("verified chart %s; revisions 1->2->2->3, retained user values and restored manifest", digest)
}
