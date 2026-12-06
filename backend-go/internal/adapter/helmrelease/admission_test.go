package helmrelease

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func checkLiveHelmAdmission(t *testing.T, r *Release, snapshot Snapshot, installed Artifact) {
	t.Helper()
	ref := map[string]any{"mode": "helm_release", "namespace": r.target.Namespace, "release_name": r.target.Name, "chart_name": r.target.Chart}
	selected := map[string]any{"chart_version": snapshot.Facts.Version}
	if installed.Digest != "" {
		selected["chart_digest"] = installed.Digest
	}
	ev, e := ReadAdmission(t.Context(), r.m, ref, []byte("test-live-helm-key"), selected, installed)
	if e != nil || ev.Configuration["helm_revision_uid"] != snapshot.Facts.RecordUID || ev.Configuration["current_chart_version"] != snapshot.Facts.Version || len(ev.Markers) != 1 || len(ev.Markers[0]) != 0 {
		t.Fatal("live admission capture", e)
	}
	current := ev.Configuration["current_chart_digest"]
	if installed.Digest != "" && current != installed.Digest || installed.Digest == "" && current != nil || ev.ConfigurationHash == nil || ev.DesiredHash == nil || *ev.ConfigurationHash != *ev.DesiredHash {
		t.Fatal("live receipt projection")
	}
	public, _ := json.Marshal(ev)
	if strings.Contains(string(public), "operator") {
		t.Fatal("user values leaked")
	}
	if installed.Digest != "" {
		installed.RecordUID = ""
		legacy, e := ReadAdmission(t.Context(), r.m, ref, []byte("test-live-helm-key"), selected, installed)
		if e != nil || legacy.Configuration["current_chart_digest"] != nil || legacy.Configuration["runtime_configuration"] == ev.Configuration["runtime_configuration"] {
			t.Fatal("old receipt proved current installation", e)
		}
	}
	t.Log("live Helm values, declarations, UID and read-only workload markers verified")
}

func TestNativeAdmissionReceipt(t *testing.T) {
	m := runtimeconn.Material{Kind: "kubernetes", Config: map[string]any{"namespace": "fixture"}}
	ref := map[string]any{"mode": "helm_release", "namespace": "fixture", "release_name": "fixture", "chart_name": "chart"}
	s := Snapshot{Target: Target{"fixture", "fixture", "chart"}, Facts: facts{RecordUID: "record", Chart: "chart", Version: "1.0", Revision: 2, Status: "deployed"}, Values: map[string]any{"private-fixture": "private-fixture"}, Manifest: "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: fixture}\n"}
	digest := "sha256:" + strings.Repeat("a", 64)
	installed := Artifact{RecordUID: "record", Version: "1.0", Revision: 2, Digest: digest}
	for _, scenario := range []string{"matching", "legacy", "reinstalled", "revision", "version", "bad_digest", "missing_uid", "pending"} {
		t.Run(scenario, func(t *testing.T) {
			live, receipt := s, installed
			switch scenario {
			case "legacy":
				receipt.RecordUID = ""
			case "reinstalled":
				live.Facts.RecordUID = "replacement"
			case "revision":
				receipt.Revision = 1
			case "version":
				receipt.Version = "0.9"
			case "bad_digest":
				receipt.Digest = "invalid"
			case "missing_uid":
				live.Facts.RecordUID = ""
			case "pending":
				live.Facts.Status = "pending-upgrade"
			}
			ev, e := live.admissionEvidence(m, ref, []byte("test-key"), map[string]any{"chart_version": "2.0"}, receipt, []map[string]any{{}})
			if scenario == "missing_uid" || scenario == "pending" {
				if e == nil {
					t.Fatal("unverified release accepted")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			current := ev.Configuration["current_chart_digest"]
			if scenario == "matching" && current != digest || scenario != "matching" && current != nil || ev.Configuration["helm_revision_uid"] != live.Facts.RecordUID {
				t.Fatal("receipt identity was not enforced", current)
			}
			raw, _ := json.Marshal(ev)
			if strings.Contains(string(raw), "private-fixture") {
				t.Fatal("private values leaked")
			}
		})
	}
}
