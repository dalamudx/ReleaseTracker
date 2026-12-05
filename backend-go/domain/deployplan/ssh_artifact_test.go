package deployplan

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestReleasedSSHArtifact(t *testing.T) {
	f := os.Getenv("RT_SSH_ARTIFACT")
	if f == "" {
		t.Skip("requires released SSH oracle")
	}
	var rows []struct {
		Name, Current, Target   string
		Selected, Channel, Want Object
		Running                 []string
		Records                 map[string]SSHImageRecord
	}
	b, e := os.ReadFile(f)
	if e != nil || json.Unmarshal(b, &rows) != nil || len(rows) < 10 {
		t.Fatal("missing release oracle")
	}
	for _, v := range rows {
		t.Run(v.Name, func(t *testing.T) {
			got, e := SSHArtifactProof(v.Selected, v.Channel, "b", v.Current, v.Target, v.Running, v.Records)
			if e != nil || !reflect.DeepEqual(got, v.Want) {
				t.Fatalf("release evidence differs: got %v want %v err %v", got, v.Want, e)
			}
		})
	}
}
func TestSSHArtifactEmptyIDs(t *testing.T) {
	r, e := SSHArtifactProof(Object{"target": []any{"1", nil}}, nil, "b", "nginx:1", "nginx:1", []string{""}, nil)
	if e != nil || r["same_artifact"] != false || len(r["image_ids"].([]any)) != 0 {
		t.Fatal("missing evidence proves nothing", e)
	}
}
