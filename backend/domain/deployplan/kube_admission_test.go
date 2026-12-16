package deployplan

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestKubeAdmissionBoundary(t *testing.T) {
	ref := Object{"mode": "kubernetes_workload", "namespace": "fixture", "kind": "Deployment", "name": "fixture"}
	var snapshot Object
	json.Unmarshal([]byte(`{"mode":"kubernetes_workload","deployment_environment_type":"kubernetes","namespace":"fixture","kind":"Deployment","name":"fixture","containers":{"a":"nginx:1","b":"nginx:1"},"recovery_scope":"workload_spec","workload":{"metadata":{"uid":"uid"},"api_spec":{"template":{"spec":{"containers":[{"name":"a","image":"nginx:1","imagePullPolicy":"Never"},{"name":"b","image":"nginx:1","imagePullPolicy":"Never"}]}}}},"artifact_evidence":{"status":"verified","images":{"containers":{"a":"nginx@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","b":"nginx@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}}}`), &snapshot)
	before, _ := json.Marshal(snapshot)
	material := deployenv.Material{Kind: "kubernetes", Config: Object{"in_cluster": true}}
	proofs := []Object{{"service": "b", "same_artifact": false}}
	read := func(target string) (Evidence, error) {
		return KubeAdmissionEvidence(material, ref, snapshot, map[string]string{"b": target}, []Object{}, proofs, []byte("key"))
	}
	if _, e := read("nginx:1"); e != ErrKubeNeverPull {
		t.Fatal("Never override admitted without opt-in", e)
	}
	ref["allow_never_pull_override"] = true
	ev, e := read("nginx:1")
	if e != nil || ev.PreRolloutHash == nil || *ev.ConfigurationHash == *ev.DesiredHash {
		t.Fatal("missing policy change or baseline", e)
	}
	b, _ := json.Marshal(ev.ConfigurationDiff)
	if strings.Contains(string(b), "/a/") || !strings.Contains(string(b), "/b/imagePullPolicy") {
		t.Fatal("unbound service changed", string(b))
	}
	after, _ := json.Marshal(snapshot)
	if string(before) != string(after) {
		t.Fatal("snapshot mutated")
	}
	ref["allow_never_pull_override"] = false
	forward, e := read("nginx:2")
	if e != nil || ev.Target != forward.Target {
		t.Fatal("binding policy changed physical ownership", e)
	}
	artifact := snapshot["artifact_evidence"].(Object)
	artifact["status"], artifact["reason"] = "unavailable", "old_revision_pod"
	if _, e := read("nginx:2"); e != ErrEvidence {
		t.Fatal("missing live artifact evidence accepted", e)
	}
	artifact["status"] = "verified"
	if _, e := KubeAdmissionEvidence(material, ref, snapshot, map[string]string{"missing": "nginx:2"}, nil, proofs, []byte("key")); e != ErrEvidence {
		t.Fatal("missing service accepted", e)
	}
	if _, e := KubeAdmissionEvidence(material, ref, snapshot, map[string]string{"b": "nginx:2"}, nil, proofs, nil); e != ErrEvidence {
		t.Fatal("missing signing key accepted", e)
	}
}

func TestKubeRefreshSameTag(t *testing.T) {
	proofs := []Object{{"service": "web", "same_artifact": false}, {"service": "peer", "same_artifact": true}}
	if !KubeRefreshSameTag("web", "nginx:1", "nginx:1", proofs) {
		t.Fatal("changed digest did not refresh the bound service")
	}
	for _, service := range []string{"peer", "missing"} {
		if KubeRefreshSameTag(service, "nginx:1", "nginx:1", proofs) {
			t.Fatalf("another service's digest triggered a refresh for %s", service)
		}
	}
	pinned := "nginx@sha256:" + strings.Repeat("a", 64)
	if KubeRefreshSameTag("web", pinned, pinned, proofs) || KubeRefreshSameTag("web", "nginx:1", "nginx:2", proofs) {
		t.Fatal("pinned or retagged image triggered a same-tag refresh")
	}
}

func TestReleasedKubeAdmission(t *testing.T) {
	path := os.Getenv("RT_KUBE_ADMISSION")
	if path == "" {
		t.Skip("requires kube-admission oracle")
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var cases []struct {
		Label, Key, Identity, Fingerprint string
		EvidenceHash                      string `json:"evidence_hash"`
		Config, Ref, Snapshot, Payload    Object
		Targets                           map[string]string
		Markers, Proofs                   []Object
		Evidence                          Evidence
	}
	d := json.NewDecoder(f)
	d.UseNumber()
	if e := d.Decode(&cases); e != nil || len(cases) != 12 {
		t.Fatal(e, len(cases))
	}
	for _, c := range cases {
		t.Run(c.Label, func(t *testing.T) {
			if !legacyjson.UpgradeSnapshot(c.Snapshot) {
				t.Fatal("ambiguous archived environment type")
			}
			before, _ := json.Marshal(c.Snapshot)
			if strings.HasSuffix(c.Label, "/refresh") {
				// The released version predates the explicit Never-to-Always binding policy.
				c.Ref["allow_never_pull_override"] = true
			}
			ev, e := KubeAdmissionEvidence(deployenv.Material{Kind: "kubernetes", Config: c.Config}, c.Ref, c.Snapshot, c.Targets, c.Markers, c.Proofs, []byte(c.Key))
			if e != nil {
				t.Fatal(e)
			}
			actual, _ := json.Marshal(ev)
			want, _ := json.Marshal(c.Evidence)
			var actualJSON, wantJSON any
			if json.Unmarshal(actual, &actualJSON) != nil || json.Unmarshal(want, &wantJSON) != nil || !reflect.DeepEqual(actualJSON, wantJSON) {
				t.Fatalf("admission projection differs\n got %s\nwant %s", actual, want)
			}
			r, e := ReviewTask(4, c.Payload, ev)
			if e != nil || r != (Review{c.Identity, c.EvidenceHash, c.Fingerprint}) {
				t.Fatal("review differs", r, e)
			}
			after, _ := json.Marshal(c.Snapshot)
			if !reflect.DeepEqual(before, after) {
				t.Fatal("snapshot mutated")
			}
		})
	}
}
