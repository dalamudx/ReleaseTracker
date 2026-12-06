package deployplan

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestKubeArtifactProof(t *testing.T) {
	a, b := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	selected := Object{"source_id": 1, "channel": "stable", "target": []any{"1.28", a}}
	for _, row := range []struct {
		name, identity, membership, target string
		same                               bool
		ids                                int
	}{
		{"exact", "nginx@" + a, "", "docker.io/library/nginx:1.28", true, 1},
		{"platform", "nginx@" + b, "confirmed", "nginx:1.28", true, 1},
		{"different", "nginx@" + b, "mismatch", "nginx:1.28", false, 1},
		{"unknown", "nginx@" + b, "unknown", "nginx:1.28", false, 1},
		{"different-source", "haproxy@" + a, "confirmed", "nginx:1.28", false, 0},
		{"different-target", "nginx@" + a, "confirmed", "haproxy:1.28", false, 1},
		{"bare-id", a, "confirmed", "nginx:1.28", false, 0},
	} {
		t.Run(row.name, func(t *testing.T) {
			proof, e := KubeArtifactProof(selected, Object{}, "web", "nginx:1.27", row.target, row.identity, row.membership)
			if e != nil || proof["same_artifact"] != row.same || len(proof["image_ids"].([]any)) != row.ids || len(proof["aliases"].([]any)) != 0 {
				t.Fatal("unexpected captured artifact decision", e)
			}
		})
	}
}

func TestReleasedKubeVersionEvidence(t *testing.T) {
	path := os.Getenv("RT_KUBE_VERSION_EVIDENCE")
	if path == "" {
		t.Skip("requires kube-version-evidence oracle")
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var rows []struct {
		Label, Identity, Membership, Target string
		Selected, Proof                     Object
	}
	d := json.NewDecoder(f)
	d.UseNumber()
	if e := d.Decode(&rows); e != nil || len(rows) != 7 {
		t.Fatal("incomplete released evidence", e)
	}
	for _, row := range rows {
		t.Run(row.Label, func(t *testing.T) {
			got, e := KubeArtifactProof(row.Selected, Object{}, "web", "nginx:1.27", row.Target, row.Identity, row.Membership)
			if e != nil || !reflect.DeepEqual(got, row.Proof) {
				t.Fatal("released version evidence differs", got, row.Proof, e)
			}
		})
	}
}
