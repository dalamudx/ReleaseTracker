package runtimeprobe

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// The queue is deliberately not simulated here: this probe exercises the native replacement and its receipt boundary.
func TestOwnedPortainerTwoReplicas(t *testing.T) {
	dir := os.Getenv("RT_PORTAINER_DIR")
	if dir == "" {
		t.Skip("requires dedicated Portainer")
	}
	if filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") || os.Getenv("RT_RUN_REAL_PORTAINER_TESTS") != "1" || os.Getenv("RT_STACK_MULTI_REPLICA_PROBE") != "1" {
		t.Fatal("invalid fixture scope")
	}
	var v struct {
		Base, Key, Pin  string
		Endpoint, Stack int64
	}
	b, e := os.ReadFile(filepath.Join(dir, "fixture.json"))
	if e != nil || json.Unmarshal(b, &v) != nil {
		t.Fatal("invalid fixture")
	}
	u, e := url.Parse(v.Base)
	if e != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		t.Fatal("not loopback")
	}
	ctx := t.Context()
	m := runtimeconn.Material{Kind: "portainer", Config: recoveryObject{"base_url": v.Base, "endpoint_id": v.Endpoint}, Secrets: recoveryObject{"api_key": v.Key}}
	owner := map[string]string{}
	for _, k := range []string{"managed-by", "target-id", "schema", "deployment-id"} {
		owner["releasetracker.io/"+k] = "fixture"
	}
	if os.Getenv("RT_STACK_MULTI_OBSERVE") == "1" {
		b, e := os.ReadFile(filepath.Join(dir, "native-intent.json"))
		intent, e2 := stackJSON(b)
		if e != nil || e2 != nil {
			t.Fatal("fixture intent")
		}
		ids := []string{}
		for n := 1; n <= 2; n++ {
			b, e = os.ReadFile(filepath.Join(dir, "candidate-"+strconv.Itoa(n)))
			if e != nil && !(n == 2 && os.IsNotExist(e) && os.Getenv("RT_STACK_MULTI_RECEIPT_FAIL") == "1") {
				t.Fatal(e)
			}
			ids = append(ids, string(b))
		}
		ref := recoveryObject{"stack_name": "rt-owned-stack", "endpoint_id": v.Endpoint, "stack_id": v.Stack}
		read := func(ids []string) ([]recoveryObject, error) {
			return ReadStackReplicaReplacements(ctx, m, ref, intent, []byte("fixture"), ids, owner)
		}
		rows, e := read(ids)
		if ids[1] == "" {
			if e == nil || rows != nil {
				t.Fatal("accepted missing receipt")
			}
			return
		}
		if e != nil || len(rows) != 2 || rows[0]["id"] != ids[0] || rows[1]["id"] != ids[1] {
			t.Fatal("verify reviewed slots", e)
		}
		if rows, e = read([]string{ids[1], ids[0]}); e == nil || rows != nil {
			t.Fatal("accepted transposed receipts")
		}
		return
	}
	p, e := NewPortainer(m)
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	s, e := p.ReviewStackImages(ctx, StackRef{v.Endpoint, v.Stack, "rt-owned-stack"}, nil)
	if e != nil {
		t.Fatal(e)
	}
	raw := map[string][]byte{}
	inv, e := s.captureNative(ctx, nil, raw)
	if e != nil || len(raw) != 3 || inv.Services["api"].Replicas != 2 || inv.Services["worker"].Replicas != 1 {
		t.Fatal("native replica count", e)
	}
	path, e := p.imageInspectPath(v.Pin)
	if e != nil {
		t.Fatal(e)
	}
	b, e = p.get(ctx, path)
	var img deployplan.SSHImageRecord
	_, digest, ok := strings.Cut(v.Pin, "@")
	if e != nil || json.Unmarshal(b, &img) != nil || !ok || !img.HasRepositoryDigest(v.Pin, digest) || img.ID == inv.Services["api"].ImageID {
		t.Fatal("wrong fixture image")
	}
	var members [2]recoveryObject
	for _, b := range raw {
		old, e := stackJSON(b)
		if e != nil {
			t.Fatal(e)
		}
		l := obj(obj(old["Config"])["Labels"])
		if l["com.docker.compose.service"] != "api" {
			continue
		}
		n, e := strconv.Atoi(text(l["com.docker.compose.container-number"]))
		if e != nil || n < 1 || n > 2 || members[n-1] != nil {
			t.Fatal("ambiguous fixture slot")
		}
		members[n-1] = old
	}
	i, e := s.replicaIntent(stackConfiguration{evidence: inv, inspections: raw}, "api", inv.Services["api"].Image, digest, []byte("fixture"))
	b, e2 := json.Marshal(i)
	if e != nil || i == nil || e2 != nil || os.WriteFile(filepath.Join(dir, "native-intent.json"), b, 0600) != nil {
		t.Fatal("save reviewed intent", e)
	}
	rejected := errors.New("fixture receipt rejected")
	for i, old := range members {
		n := i + 1
		if _, e = replicaBody(old, 3-n, v.Pin, img.ID, owner); e == nil {
			t.Fatal("accepted another slot")
		}
		body, e := replicaBody(old, n, v.Pin, img.ID, owner)
		if e != nil {
			t.Fatal(e)
		}
		count := 0
		e = s.replaceReplica(ctx, old, old, body, img.ID, inv.Engine, func(context.Context) error { return nil }, func(_ context.Context, id string) error {
			count++
			if n == 2 && os.Getenv("RT_STACK_MULTI_RECEIPT_FAIL") == "1" {
				return rejected
			}
			return os.WriteFile(filepath.Join(dir, "candidate-"+strconv.Itoa(n)), []byte(id), 0600)
		})
		if count != 1 {
			t.Fatalf("slot %d: %d create receipts: %v", n, count, e)
		}
		if n == 2 && os.Getenv("RT_STACK_MULTI_RECEIPT_FAIL") == "1" {
			if !errors.Is(e, rejected) {
				t.Fatal(e)
			}
			return
		}
		if e != nil {
			t.Fatal(e)
		}
	}
}
