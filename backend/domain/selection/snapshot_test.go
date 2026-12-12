package selection

import (
	"encoding/json"
	"os"
	"testing"
)

func TestSnapshotMatchesFrozenRelease(t *testing.T) {
	f, err := os.Open("../../../compat/currentview/release.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.UseNumber()
	var actual map[string]struct {
		Proof *struct {
			ConfigHash           string `json:"config_hash"`
			Key, Revision, State string
			Source, Target       map[string]any
		}
		Selections [][]*string
	}
	if err = dec.Decode(&actual); err != nil {
		t.Fatal(err)
	}
	if actual["empty"].Proof != nil {
		t.Fatal("empty fixture not empty")
	}
	for _, name := range []string{"ready", "inventory_mismatch"} {
		sample := actual[name]
		p := sample.Proof
		hash, err := Hash(p.Source)
		if err != nil || hash != p.ConfigHash {
			t.Fatal("source parity", err)
		}
		rev, err := Revision(hash, p.Key, p.State, p.Target)
		if err != nil || rev != p.Revision {
			t.Fatal("revision parity", err)
		}
		s := Snapshot{Key: p.Key, State: p.State, ConfigHash: hash, Revision: rev, Inventory: "first"}
		current := "first"
		if name == "inventory_mismatch" {
			current = "next"
		}
		state, reason, err := s.Status(hash, &current, "scan", p.Target)
		expected := sample.Selections[0]
		if err != nil || state != *expected[0] || (reason == nil) != (expected[1] == nil) || (reason != nil && *reason != *expected[1]) {
			t.Fatal(name, "state drift")
		}
		for _, field := range []string{"version", "tag_name", "artifact_digest", "commit_sha", "chart_version", "logical_version"} {
			saved := p.Target[field]
			p.Target[field] = "changed"
			v, _, e := s.Status(hash, &s.Inventory, "scan", p.Target)
			p.Target[field] = saved
			if e != nil || v != "pending" {
				t.Fatal("revision did not bind", field)
			}
		}
	}
}
func TestNoLostFailure(t *testing.T) {
	if _, err := Hash(1.5); err == nil {
		t.Fatal("unsupported input treated as valid evidence")
	}
	reason := "Highest candidate manifest is not confirmed"
	s := Snapshot{Key: "stable", ConfigHash: "c", State: "pending", Inventory: "a", Reason: &reason}
	s.Revision, _ = Revision(s.ConfigHash, s.Key, s.State, nil)
	for _, tc := range []struct {
		hash, origin string
		inventory    *string
		want         string
	}{{"c", "live", &s.Inventory, "manifest_unconfirmed"}, {"c", "bootstrap", &s.Inventory, "awaiting_check"}, {"d", "live", &s.Inventory, "awaiting_check"}, {"c", "live", nil, "awaiting_check"}} {
		state, reason, err := s.Status(tc.hash, tc.inventory, tc.origin, nil)
		if err != nil || state != "pending" || reason == nil || *reason != tc.want {
			t.Fatal("wrong reason", tc.want)
		}
	}
}
