package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Deterministic platform-imageID replay in copies of the submitted live task. The host runtime may report the index directly; never substitute the replay verdict for its live probe.
func checkMembershipOutage(t *testing.T, parent *Queue, dbDir, dir, tag, image string, cid int64) {
	t.Helper()
	ctx := t.Context()
	read := func(suffix string) []byte {
		b, e := os.ReadFile(filepath.Join(dir, tag+suffix))
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	index := read("-index")
	actual := fmt.Sprintf("sha256:%x", sha256.Sum256(read("-manifest")))
	q, e := OpenQueue(ctx, cloneFetchSnapshot(t, parent, dbDir))
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	down := true
	membership := source.ManifestMembership(q.DiscoverySource, discoveryTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method == "GET" && req.URL.Host == "auth.docker.io" && req.URL.Path == "/token" && req.Header.Get("Authorization") == "" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewBufferString(`{"token":"pull"}`))}, nil
		}
		if req.Method != "GET" || req.URL.Host != "registry-1.docker.io" || req.Header.Get("Authorization") != "Bearer pull" || req.URL.Path != fmt.Sprintf("/v2/library/nginx/manifests/sha256:%x", sha256.Sum256(index)) {
			t.Fatal("unexpected registry request")
		}
		status := 200
		if down {
			status = 503
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(index))}, nil
	}))
	probe := func(ctx context.Context, cfg, v readiness.Object) (readiness.Object, error) {
		digest := v["target_digests"].(fields)["web"].(string)
		got := membership(ctx, 10, image, digest, actual)
		if down && got == "unknown" {
			return fields{"outcome": "unknown", "message": readiness.ImageUnverified}, nil
		}
		if !down && got == "confirmed" {
			return fields{"outcome": "healthy", "pod_stability": "fixed-platform-pod", readiness.WorkloadAutoReady: true}, nil
		}
		t.Fatalf("membership %s, unavailable=%v", got, down)
		return nil, nil
	}
	now := time.Now().Add(time.Second)
	q.now = func() time.Time { return now }
	step := func() {
		t.Helper()
		if ok, e := q.ObserveReadiness(ctx, probe); !ok || e != nil {
			t.Fatal("observation", ok, e)
		}
	}
	step()
	eqQuery(t, q, "waiting:unknown:image_digest_unverified", `SELECT state||':'||outcome||':'||json_extract(result,'$.message') FROM deployment_observations WHERE task_id=?`, cid)
	expired, e := OpenQueue(ctx, cloneFetchSnapshot(t, q, dbDir))
	if e != nil {
		t.Fatal(e)
	}
	defer expired.Close()
	expired.now = func() time.Time { return now.Add(time.Hour) }
	if ok, e := expired.ObserveReadiness(ctx, probe); !ok || e != nil {
		t.Fatal(ok, e)
	}
	if ok, e := expired.FinalizeReadiness(ctx); !ok || e != nil {
		t.Fatal(ok, e)
	}
	eqQuery(t, expired, "needs_attention:image_digest_unverified", `SELECT state||':'||message FROM tasks WHERE id=?`, cid)
	if replay, e := expired.Claim(ctx, "deploy", time.Minute, 1); replay != nil || e != nil {
		t.Fatal("expired observation reclaimed", e)
	}
	down = false
	now = now.Add(10 * time.Second)
	step()
	now = now.Add(15 * time.Second)
	step()
	if ok, e := q.FinalizeReadiness(ctx); !ok || e != nil {
		t.Fatal(ok, e)
	}
	eqQuery(t, q, "succeeded:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, cid)
	t.Log("Database-copy replay: registry 503 -> unknown; expired copy -> image_digest_unverified/no claim; restored registry -> same attempt succeeded")
}
