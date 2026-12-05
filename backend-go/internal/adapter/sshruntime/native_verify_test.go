package sshruntime

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"os"
	"strings"
	"testing"
)

func TestNativeReplicas(t *testing.T) {
	cid := strings.Repeat("a", 64)
	img := "sha256:" + strings.Repeat("b", 64)
	for _, v := range []string{"running", "paused", "missing", "extra", "peer", "oneoff", "wrong-image", "unhealthy", "required-health"} {
		t.Run(v, func(t *testing.T) {
			read := func(args []string) (string, error) {
				if args[1] == "ps" {
					if v == "missing" {
						return "", nil
					}
					if v == "extra" {
						return cid + "\n" + strings.Repeat("c", 64), nil
					}
					return cid, nil
				}
				state := map[string]any{"Running": true, "Status": "running"}
				l := map[string]string{"com.docker.compose.project": "owned", "com.docker.compose.service": "b"}
				native := img
				switch v {
				case "paused":
					state["Paused"] = true
				case "peer":
					l["com.docker.compose.service"] = "a"
				case "oneoff":
					l["com.docker.compose.oneoff"] = "True"
				case "wrong-image":
					native = "sha256:" + strings.Repeat("1", 64)
				case "unhealthy":
					state["Health"] = map[string]string{"Status": "starting"}
				}
				b, _ := json.Marshal([]any{map[string]any{"Id": cid, "Image": native, "Config": map[string]any{"Labels": l}, "State": state}})
				return string(b), nil
			}
			ok, _ := verifyNativeReplicas("docker", "owned", "b", img, 1, v == "required-health", read)
			if ok != (v == "running") {
				t.Fatal("native verification", v, ok)
			}
		})
	}
}
func TestOwnedEngineReplicas(t *testing.T) {
	f := os.Getenv("RT_NATIVE_REPLICAS")
	if f == "" {
		t.Skip("isolated daemon only")
	}
	var v struct {
		Project, Image string
		Alias, Digest  string
		Records        map[string]json.RawMessage
		Held, Selected json.RawMessage
	}
	b, e := os.ReadFile(f)
	if e != nil || json.Unmarshal(b, &v) != nil {
		t.Fatal("invalid fixture")
	}
	for name, raw := range map[string]json.RawMessage{"held": v.Held, "selected": v.Selected} {
		var inspect []struct{ ID string }
		if json.Unmarshal(raw, &inspect) != nil || len(inspect) != 1 {
			t.Fatal("missing inspect")
		}
		read := func(args []string) (string, error) {
			if args[1] == "ps" {
				return inspect[0].ID, nil
			}
			if args[1] == "image" {
				b, ok := v.Records[args[len(args)-1]]
				if !ok {
					t.Fatal("mutable reference inspected")
				}
				return string(b), nil
			}
			return string(raw), nil
		}
		ids, records, e := runningSSHArtifacts("docker", v.Project, name, read)
		if e != nil {
			t.Fatal("collect native facts", e)
		}
		proof, e := deployplan.SSHArtifactProof(deployplan.Object{"target": []any{"1.0", v.Digest}}, nil, name, v.Alias, v.Alias, ids, records)
		if e != nil || proof["same_artifact"] != (name == "selected") {
			t.Fatal("running service behind shared tag not identified", name, e)
		}
		ok, e := verifyNativeReplicas("docker", v.Project, name, v.Image, 1, false, read)
		if e != nil || ok != (name == "selected") {
			t.Fatal("native tag is not running image evidence", name, e)
		}
	}
}
