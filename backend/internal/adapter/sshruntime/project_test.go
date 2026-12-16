package sshruntime

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestAdmissionReason(t *testing.T) {
	for _, tc := range []struct {
		err       error
		code      string
		permanent bool
	}{
		{ErrPinMismatch, "ssh_host_key_unverified", true},
		{errImagePlan, "invalid_compose_image_plan", true},
		{errProject, "ssh_compose_project_unverified", false},
		{errDiscovery, "ssh_discovery_unverified", false},
		{errIdentity, "ssh_inspection_failed", false},
	} {
		if code, permanent := AdmissionReason(tc.err); code != tc.code || permanent != tc.permanent {
			t.Errorf("%v: %s, permanent=%t", tc.err, code, permanent)
		}
	}
}

func TestReleasedComposeProject(t *testing.T) {
	p := os.Getenv("RT_SSH_PROJECT")
	if p == "" {
		t.Skip("requires ssh-project oracle")
	}
	raw, e := os.ReadFile(p)
	var rows []struct {
		Target ComposeProject
		Exists bool
		Inputs map[string]*string
		Args   []string
	}
	if e != nil || json.Unmarshal(raw, &rows) != nil || len(rows) < 10 {
		t.Fatal("missing oracle")
	}
	for i, r := range rows {
		got, e := r.Target.ProjectArgs(r.Exists)
		if r.Inputs != nil {
			got, e = r.Target.renderArgs(SourceInputs{r.Inputs})
		}
		if (e != nil) != (r.Args == nil) || !reflect.DeepEqual(got, r.Args) {
			t.Fatal("argv or refusal differs", i, e)
		}
	}
}
func TestScopedComposeArguments(t *testing.T) {
	p := ComposeProject{Project: "bound", Dir: "/project", Config: []string{"compose.yaml"}, Tool: "docker_compose", Strategy: "source"}
	for _, names := range [][]string{nil, {""}, {"-d"}, {"a", "a"}, {"a b"}} {
		if _, e := p.RecreateArgs(false, names); e == nil {
			t.Fatal("invalid service scope", names)
		}
	}
	argv, e := p.RecreateArgs(false, []string{"selected"})
	if e != nil || !reflect.DeepEqual(argv[6:], []string{"up", "-d", "--no-deps", "--no-build", "--force-recreate", "selected"}) {
		t.Fatal(argv, e)
	}
}
