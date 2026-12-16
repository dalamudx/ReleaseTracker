package deployplan

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSameTagUpdate(t *testing.T) {
	proof := Object{"target": []any{"stable", "sha256:" + strings.Repeat("a", 64)}, "same_artifact": false}
	ev := Evidence{Configuration: Object{"current_image": "registry:5000/app:stable"}, VersionEvidence: []Object{proof}}
	if ev.SameTagUpdate() {
		t.Fatal("missing running image identity treated as a change")
	}
	proof["image_ids"] = []any{"sha256:" + strings.Repeat("b", 64)}
	if !ev.SameTagUpdate() {
		t.Fatal("same-tag container change missing")
	}
	proof["service"] = "web"
	ev.Configuration["current_services"] = Object{"web": "app:old", "peer": "app:stable"}
	if ev.SameTagUpdate() {
		t.Fatal("another service's tag was used")
	}
	proof["service"] = "peer"
	for _, same := range []any{true, nil, false} {
		proof["same_artifact"] = same
		if ev.SameTagUpdate() != (same == false) {
			t.Fatalf("same_artifact=%v", same)
		}
	}
}

func TestPublicSameTagUpdates(t *testing.T) {
	from, to := "sha256:"+strings.Repeat("b", 64), "sha256:"+strings.Repeat("a", 64)
	proof := Object{"service": "web", "target": []any{"stable", to}, "same_artifact": false, "image_ids": []any{"private-registry/web@" + from}}
	ev := Evidence{Configuration: Object{"mode": "kubernetes_workload", "current_services": Object{"web": "private-registry/web:stable"}}, VersionEvidence: []Object{proof, {"service": "db", "same_artifact": true}}}
	summary, err := PublicSummary("fixture", nil, ev)
	if err != nil {
		t.Fatal(err)
	}
	updates := summary["same_tag_updates"].([]Object)
	if len(updates) != 1 || updates[0]["service"] != "web" || updates[0]["tag"] != "stable" || updates[0]["current_digest"] != from || updates[0]["target_digest"] != to || len(updates[0]) != 4 {
		t.Fatal(updates)
	}
	ev.Configuration["mode"] = "compose"
	proof["image_ids"] = []any{from}
	if update := ev.sameTagUpdate(proof); update["current_digest"] != nil || update["target_digest"] != to {
		t.Fatal("engine ID exposed as registry digest", update)
	}
	proof["target"] = []any{"stable", "invalid"}
	if ev.SameTagUpdate() {
		t.Fatal("invalid target digest accepted")
	}
}

func TestPublicSummaryBoundary(t *testing.T) {
	ev := Evidence{Runtime: "private-runtime-url", Target: "private-target", Configuration: Object{"environment": []any{"PASSWORD=private-value"}}, Recovery: "ssh_files", VersionEvidence: []Object{{"service": "web", "same_artifact": true, "private": "private-proof"}, {"service": "api", "same_artifact": false}}}
	p := Object{"targets": []any{Object{"secret": "private-payload"}}, "private": "private-payload"}
	summary, e := PublicSummary("public-label", p, ev)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(summary)
	if e != nil || strings.Contains(string(raw), "private-") {
		t.Fatal("private evidence escaped summary", e)
	}
	if len(summary) != 11 || summary["source_count"] != 1 || summary["automatic_rollback"] != false || summary["includes_application_data"] != false {
		t.Fatal(summary)
	}
	unchanged := summary["unchanged_services"].([]any)
	if len(unchanged) != 1 || unchanged[0] != "web" {
		t.Fatal(unchanged)
	}
	ev.ConfigurationDiff = Object{}
	summary, e = PublicSummary("public-label", p, ev)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := summary["configuration_diff"]; !ok {
		t.Fatal("empty public diff was omitted")
	}
}

func TestOwnershipMarkers(t *testing.T) {
	good := Object{prefix + "managed-by": "installation", prefix + "target-id": "target", prefix + "schema": "1"}
	for _, c := range []struct {
		markers []Object
		want    string
	}{
		{nil, "marker_missing"},
		{[]Object{{}}, "marker_missing"},
		{[]Object{good}, ""},
		{[]Object{good, {}}, "marker_missing"},
		{[]Object{{prefix + "managed-by": "foreign", prefix + "schema": "2"}}, "foreign_owner"},
		{[]Object{{prefix + "target-id": "different", prefix + "schema": "2"}}, "target_marker_conflict"},
		{[]Object{{prefix + "schema": "2"}}, "marker_schema_unsupported"},
		{[]Object{{prefix + "managed-by": false}}, "foreign_owner"},
		{[]Object{{prefix + "target-id": Object{}}}, "target_marker_conflict"},
		{[]Object{{prefix + "schema": []any{}}}, "marker_schema_unsupported"},
	} {
		if got := (Evidence{Markers: c.markers}).OwnershipReason("installation", "target"); got != c.want {
			t.Fatalf("got %s want %s", got, c.want)
		}
	}
}
