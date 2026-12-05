package runtimeprobe

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestRecoveryUIDAndMutableTag(t *testing.T) {
	ref := WorkloadRef{Namespace: "fixture", Name: "web", Kind: "Deployment"}
	meta := recoveryObject{"kind": "Deployment", "name": "web", "namespace": "fixture", "uid": "live", "generation": json.Number("4"), "resourceVersion": "10"}
	live := recoveryObject{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": meta, "spec": recoveryObject{"template": recoveryObject{"spec": recoveryObject{"containers": []any{recoveryObject{"name": "web", "image": "nginx:current"}}}}}}
	pins := recoveryObject{"web": "nginx@sha256:" + strings.Repeat("a", 64)}
	snap := recoveryObject{"mode": "kubernetes_workload", "runtime_type": "kubernetes", "kind": "Deployment", "namespace": "fixture", "name": "web", "workload": recoveryObject{"metadata": recoveryObject{"uid": "live"}}, "containers": pins}
	review, e := reviewWorkloadRecovery(ref, live, snap)
	if e != nil || review.media != "application/strategic-merge-patch+json" {
		t.Fatal(e)
	}
	meta["uid"] = "replacement"
	if r, e := reviewWorkloadRecovery(ref, live, snap); !errors.Is(e, ErrWorkloadChanged) || r.body != "" {
		t.Fatal("replacement accepted")
	}
	meta["uid"] = "live"
	pins["web"] = "nginx:prior"
	if r, e := reviewWorkloadRecovery(ref, live, snap); !errors.Is(e, ErrRecoverySnapshot) || r.body != "" {
		t.Fatal("unproven mutable tag accepted")
	}
}
