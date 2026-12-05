package sshruntime

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestReleasedDiscovery(t *testing.T) {
	f := os.Getenv("RT_SSH_DISCOVERY")
	if f == "" {
		t.Skip("requires released discovery oracle")
	}
	var cases []struct {
		Mode     string
		Commands map[string]struct {
			Out, Stderr string
			OK          bool
		}
		Result json.RawMessage
	}
	b, e := os.ReadFile(f)
	if e != nil || json.Unmarshal(b, &cases) != nil || len(cases) != 11 {
		t.Fatal("missing oracle cases")
	}
	for _, v := range cases {
		t.Run(v.Mode, func(t *testing.T) {
			r := discoverProjects(func(cmd string) (probeResult, error) {
				p, ok := v.Commands[cmd]
				if !ok {
					t.Fatalf("unrecognized command %q", cmd)
				}
				return probeResult{p.Out, p.Stderr, p.OK}, nil
			})
			wire, e := json.Marshal(r)
			var want, got any
			if e != nil || json.Unmarshal(v.Result, &want) != nil || json.Unmarshal(wire, &got) != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("want %s got %s", v.Result, wire)
			}
			if strings.Contains(string(wire), "synthetic-private-value") {
				t.Fatal("leaked container labels")
			}
		})
	}
}
func TestVerifyDiscovery(t *testing.T) {
	p := ComposeProject{Project: "sample", Dir: "/sample", Config: []string{"compose.yml"}, Tool: "docker_compose"}
	item := candidate("docker", p.Project, []map[string]string{{composeLabel + "project.working_dir": p.Dir, composeLabel + "project.config_files": p.Config[0]}}, []string{p.Tool}, false)
	p.Discovery = item.ID
	result := ProjectDiscovery{Items: []ProjectItem{item}}
	if e := p.verifyDiscovery(result); e != nil {
		t.Fatal(e)
	}
	p.Env = []string{"fresh.env"}
	if e := p.verifyDiscovery(result); e == nil {
		t.Fatal("changed env authorized")
	}
	p.Env = nil
	result.Items[0].Warnings = []string{"incomplete_discovery"}
	if e := p.verifyDiscovery(result); e == nil {
		t.Fatal("truncated discovery authorized")
	}
}
