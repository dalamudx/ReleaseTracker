package sshruntime

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestReleasedOverride(t *testing.T) {
	f := os.Getenv("RT_SSH_OVERRIDE")
	if f == "" {
		t.Skip("requires override oracle")
	}
	var cases []struct {
		Name, Staged              string
		Recovery                  map[string]any
		Target                    ComposeProject
		Inputs                    map[string]*string
		Rendered, Actual, Summary map[string]any
		Targets                   map[string]string
	}
	b, e := os.ReadFile(f)
	if e != nil || json.Unmarshal(b, &cases) != nil || len(cases) != 18 {
		t.Fatal("missing override oracle")
	}
	for _, v := range cases {
		t.Run(v.Name, func(t *testing.T) {
			p, sum, e := v.Target.SourcePreview(v.Inputs, v.Rendered, v.Targets, map[string]string{})
			if v.Summary == nil {
				if e == nil {
					t.Fatal("unauthorized override accepted")
				}
				return
			}
			if e != nil || p.staged != v.Staged || !reflect.DeepEqual(sum, v.Summary) || p.ValidateRendered(v.Actual) != nil {
				t.Fatalf("incompatible override: err=%v, bytes=%t, summary=%t", e, p.staged == v.Staged, reflect.DeepEqual(sum, v.Summary))
			}
			current := map[string]string{}
			for name := range v.Targets {
				current[name] = v.Rendered["services"].(map[string]any)[name].(map[string]any)["image"].(string)
			}
			m := runtimeconn.Material{Kind: "ssh", ID: 7, Config: map[string]any{"host": "fixture.invalid", "port": 22, "username": "reader", "host_key": "fixture-pin"}, Secrets: map[string]any{"password": "not-for-snapshot"}}
			point, e := v.Target.deploymentSnapshot(m, runtimeconn.SSHProjectOwner{Project: v.Target.Project, Directory: v.Target.Dir}, strings.Repeat("a", 32), SourceInputs{v.Inputs}, p, sum, current, nil)
			wire, _ := json.Marshal(point)
			want, _ := json.Marshal(v.Recovery)
			if e != nil || string(wire) != string(want) {
				t.Fatal("private recovery point differs from released plan", e)
			}
			v.Actual["volumes"] = map[string]any{"peer": nil}
			if p.ValidateRendered(v.Actual) == nil {
				t.Fatal("non-image change accepted")
			}
		})
	}
}
func TestOverrideRejectsUnownedInput(t *testing.T) {
	if _, e := ownedOverride("services: {a: {image: nginx:1, volumes: []}}"); e == nil {
		t.Fatal("accepted unmanaged override content")
	}
}
