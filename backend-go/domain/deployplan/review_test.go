package deployplan

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestReleasedReview(t *testing.T) {
	file := os.Getenv("RT_DEPLOY_PLAN")
	if file == "" {
		t.Skip("requires released deployment plan oracle")
	}
	f, e := os.Open(file)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.UseNumber()
	var cases []struct {
		Label             string
		Payload           Object
		Evidence          Evidence
		Identity          string
		EvidenceHash      string `json:"evidence_hash"`
		Fingerprint       string
		Verified          bool
		ConfigurationHash string `json:"configuration_hash"`
		Reason            string
	}
	if e = d.Decode(&cases); e != nil || len(cases) != 34 {
		t.Fatal(len(cases), e)
	}
	for _, v := range cases {
		t.Run(v.Label, func(t *testing.T) {
			if got := VersionPolicyReason(v.Payload, v.Evidence); got != v.Reason {
				t.Fatalf("policy: got %q want %q", got, v.Reason)
			}
			r, e := ReviewTask(4, v.Payload, v.Evidence)
			if e != nil || r != (Review{v.Identity, v.EvidenceHash, v.Fingerprint}) {
				t.Fatal("private review hashes differ", e)
			}
			if TargetsVerified(v.Payload, v.Evidence) != v.Verified {
				t.Fatal("different target proof disposition")
			}
			h, e := ConfigurationHash([]byte("test-only-identity"), v.Evidence.Configuration)
			if e != nil || h != v.ConfigurationHash {
				t.Fatal("configuration HMAC differs", e)
			}
		})
	}
}
func TestConfigurationTrustBoundary(t *testing.T) {
	var key = []byte("fixture")
	a := Object{"settings": Object{"labels": []any{"user=keep", prefix + "deployment-id=123"}}}
	b := Object{"settings": Object{"labels": Object{"user": "keep"}}}
	x, e := ConfigurationHash(key, a)
	if e != nil {
		t.Fatal(e)
	}
	y, e := ConfigurationHash(key, b)
	if e != nil || x != y {
		t.Fatal("marker-only difference")
	}
	if !reflect.DeepEqual(a["settings"].(Object)["labels"], []any{"user=keep", prefix + "deployment-id=123"}) {
		t.Fatal("modified input")
	}
	z, e := ConfigurationHash([]byte("other"), a)
	if e != nil || z == x {
		t.Fatal("hash not bound to key")
	}
	if TargetsVerified(Object{}, Evidence{}) {
		t.Fatal("empty inventory authorized")
	}
}
