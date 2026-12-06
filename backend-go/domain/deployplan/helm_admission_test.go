package deployplan

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func TestHelmAdmissionBoundary(t *testing.T) {
	m := runtimeconn.Material{Kind: "kubernetes", Config: Object{"in_cluster": true}}
	ref := Object{"mode": "helm_release", "namespace": "fixture", "release_name": "fixture", "chart_name": "fixture"}
	snapshot := Object{"mode": "helm_release", "namespace": "fixture", "release_name": "fixture", "chart_name": "fixture", "chart_version": "1.0", "revision": 2,
		"helm_configuration": Object{"schema": 1, "values": Object{"private-fixture": "private-fixture"}, "manifest": "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: fixture, creationTimestamp: 2026-01-01}\ndata: {key: private-fixture}\n"}}
	key := []byte("test-only-helm")
	read := func() (Evidence, error) {
		return HelmAdmissionEvidence(m, ref, snapshot, Object{"chart_version": "2.0"}, nil, []Object{}, key)
	}
	first, e := read()
	if e != nil || *first.ConfigurationHash == *first.DesiredHash {
		t.Fatal("missing reviewed change", e)
	}
	public, _ := json.Marshal(first)
	if strings.Contains(string(public), "private-fixture") {
		t.Fatal("private declaration exposed")
	}
	ref["chart_revision"], ref["chart_digest"] = 99, "old-receipt"
	withReceipt, e := read()
	if e != nil || first.Target != withReceipt.Target {
		t.Fatal("receipt changed ownership", e)
	}
	h := snapshot["helm_configuration"].(Object)
	h["values"].(Object)["private-fixture"] = "changed-private-fixture"
	changed, e := read()
	if e != nil || *first.ConfigurationHash == *changed.ConfigurationHash || first.Configuration["runtime_configuration"] == changed.Configuration["runtime_configuration"] {
		t.Fatal("private change did not invalidate evidence", e)
	}
	key = nil
	if _, e := read(); e != ErrEvidence {
		t.Fatal("missing signing key accepted", e)
	}
	key = []byte("test-only-helm")
	ref["release_name"] = "different"
	if _, e := read(); e != ErrEvidence {
		t.Fatal("another release accepted", e)
	}
	ref["release_name"] = "fixture"
	for _, invalid := range []string{"", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: fixture}\ndata: {value: 2026-01-01}", "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: fixture}\ndata: {value: .nan}"} {
		h["manifest"] = invalid
		if _, e := read(); e != ErrEvidence {
			t.Fatal("invalid declaration accepted", e)
		}
	}
}
