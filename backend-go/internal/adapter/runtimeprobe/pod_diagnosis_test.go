package runtimeprobe

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func TestIsolatedK3sPodDiagnosis(t *testing.T) {
	if os.Getenv("RT_K3S_POD_DIAGNOSIS") != "1" {
		t.Skip("requires isolated-k3s.sh")
	}
	dir, ns := os.Getenv("RT_K3S_DIR"), os.Getenv("RT_K3S_NS")
	if filepath.Dir(dir) != "/data/temp" || !regexp.MustCompile(`^rt-go-check-[0-9a-f]{24}$`).MatchString(ns) {
		t.Fatal("invalid fixture")
	}
	access, err := os.ReadFile(filepath.Join(dir, "access.json"))
	if err != nil {
		t.Fatal(err)
	}
	k, err := NewKubernetes(runtimeconn.Material{Kind: "kubernetes", Config: map[string]any{"namespace": ns}, Secrets: map[string]any{"kubeconfig": string(access)}})
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	f, err := os.Open(filepath.Join(dir, "diagnosis.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var v map[string]any
	d := json.NewDecoder(f)
	d.UseNumber()
	if err = d.Decode(&v); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cfg := map[string]any{"target_ref": map[string]any{"kind": "Deployment", "name": "fixture", "namespace": ns}}
	for {
		res, err := k.DeploymentReadiness(nil)(ctx, cfg, v)
		if err != nil {
			t.Fatal(err)
		}
		if res["outcome"] == "unhealthy" && res["message"] == "invalid_image" && res["retryable_pull"] != true {
			return
		}
		if res["outcome"] != "pending" {
			t.Fatal(res)
		}
		select {
		case <-ctx.Done():
			t.Fatal("Pod diagnosis timed out")
		case <-time.After(time.Second):
		}
	}
}
func TestReleasedPodDiagnosis(t *testing.T) {
	p := os.Getenv("RT_POD_DIAGNOSIS")
	if p == "" {
		t.Skip("requires pod-diagnosis oracle")
	}
	raw, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	var cases [][3]string
	if e = json.Unmarshal(raw, &cases); e != nil || len(cases) != 21 {
		t.Fatal(len(cases), e)
	}
	for _, c := range cases {
		var s podContainerState
		s.Waiting.Reason = c[0]
		s.Waiting.Message = c[1]
		if got := s.diagnosis(); got != c[2] {
			t.Errorf("%s %q: got %q want %q", c[0], c[1], got, c[2])
		}
	}
}
