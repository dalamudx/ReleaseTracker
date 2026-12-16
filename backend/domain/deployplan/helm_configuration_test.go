package deployplan

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"os"
	"reflect"
	"testing"
)

func TestReleasedHelmConfiguration(t *testing.T) {
	path := os.Getenv("RT_HELM_ADMISSION")
	if path == "" {
		t.Skip("requires released Helm admission oracle")
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var fixture struct {
		Cases []struct {
			Label, Key, Identity, Fingerprint                  string
			EvidenceHash                                       string `json:"evidence_hash"`
			Snapshot, Observed, Config, Ref, Selected, Payload Object
			CurrentDigest                                      *string `json:"current_digest"`
			Markers                                            []Object
			Evidence                                           Evidence
		}
		Rejected []struct {
			Label    string
			Snapshot Object
		}
	}
	d := json.NewDecoder(f)
	d.UseNumber()
	if e := d.Decode(&fixture); e != nil || len(fixture.Cases) != 6 || len(fixture.Rejected) != 4 {
		t.Fatal("invalid released fixture", e)
	}
	for _, c := range fixture.Cases {
		t.Run(c.Label, func(t *testing.T) {
			if !legacyjson.UpgradeSnapshot(c.Snapshot) {
				t.Fatal("ambiguous archived environment type")
			}
			before, _ := json.Marshal(c.Snapshot)
			got, e := HelmConfiguration(c.Snapshot)
			delete(c.Observed, "chart_digest")
			if e != nil || !reflect.DeepEqual(got, c.Observed) {
				t.Fatal("released Helm declaration mismatch", e)
			}
			ev, e := HelmAdmissionEvidence(deployenv.Material{Kind: "kubernetes", Config: c.Config}, c.Ref, c.Snapshot, c.Selected, c.CurrentDigest, c.Markers, []byte(c.Key))
			if e != nil {
				t.Fatal(e)
			}
			actual, _ := json.Marshal(ev)
			want, _ := json.Marshal(c.Evidence)
			var actualJSON, wantJSON any
			if json.Unmarshal(actual, &actualJSON) != nil || json.Unmarshal(want, &wantJSON) != nil || !reflect.DeepEqual(actualJSON, wantJSON) {
				t.Fatalf("Helm evidence mismatch\n got %s\nwant %s", actual, want)
			}
			r, e := ReviewTask(4, c.Payload, ev)
			if e != nil || r != (Review{c.Identity, c.EvidenceHash, c.Fingerprint}) {
				t.Fatal("Helm review mismatch", r, e)
			}
			after, _ := json.Marshal(c.Snapshot)
			if string(before) != string(after) {
				t.Fatal("mutated snapshot")
			}
		})
	}
	for _, c := range fixture.Rejected {
		t.Run(c.Label, func(t *testing.T) {
			if got, e := HelmConfiguration(c.Snapshot); e == nil || got != nil {
				t.Fatal("accepted rejected declaration")
			}
		})
	}
}
