package sshruntime

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestReleasedComposeImagePlan(t *testing.T) {
	p := os.Getenv("RT_SSH_IMAGE_PLAN")
	if p == "" {
		t.Skip("requires released SSH plan oracle")
	}
	data, e := os.ReadFile(p)
	var rows []struct {
		Name, Raw, Staged string
		Proof             SourceEvidence
		Variable          bool
		Inputs            map[string]*string
		EnvFiles          []string
		Process           map[string]string
		Dotenv            *string
		Summary           map[string]any
		Diff              map[string]any
		Rendered, Actual  map[string]any
		Targets           map[string]string
		Plan, Valid       bool
	}
	if e != nil || json.Unmarshal(data, &rows) != nil || len(rows) < 10 {
		t.Fatal("invalid fixture")
	}
	for _, r := range rows {
		t.Run(r.Name, func(t *testing.T) {
			if r.Plan {
				p := ComposeProject{Project: "fixture", Dir: "/owned", Config: []string{"compose.yml"}, Tool: "docker_compose", Strategy: "source", Env: r.EnvFiles}
				inputs := r.Inputs
				if inputs == nil {
					inputs = map[string]*string{"/owned/compose.yml": &r.Raw, "/owned/.env": r.Dotenv}
				}
				_, _, proof, e := p.ReviewSource([]byte("fixture-state-only"), SourceInputs{inputs}, r.Rendered, r.Targets, r.Process)
				if e != nil || proof != r.Proof {
					t.Fatal("private release evidence differs", e)
				}
				current := map[string]string{}
				for name := range r.Targets {
					current[name] = r.Rendered["services"].(map[string]any)[name].(map[string]any)["image"].(string)
				}
				if !reflect.DeepEqual(sshImageDiff(current, r.Targets), r.Diff) {
					t.Fatal("released public image diff differs")
				}
			}
			if r.Variable {
				project := ComposeProject{Project: "fixture", Dir: "/owned", Config: []string{"compose.yml"}, Tool: "docker_compose", Strategy: "source", Env: r.EnvFiles}
				v, summary, e := project.SourcePreview(r.Inputs, r.Rendered, r.Targets, r.Process)
				if (e == nil) != r.Plan || !reflect.DeepEqual(r.Summary, summary) || e == nil && (v.staged != r.Staged || (v.ValidateRendered(r.Actual) == nil) != r.Valid) {
					t.Fatal("environment provenance, staged bytes, or released review differs", e)
				}
				return
			}
			v, e := PlanLiteralImages(r.Raw, r.Rendered, r.Targets)
			project := ComposeProject{Project: "fixture", Dir: "/owned", Config: []string{"compose.yml"}, Tool: "docker_compose", Strategy: "source"}
			review, summary, pe := project.SourcePreview(map[string]*string{"/owned/compose.yml": &r.Raw, "/owned/.env": r.Dotenv}, r.Rendered, r.Targets, map[string]string{})
			if (pe == nil) != r.Plan || !reflect.DeepEqual(r.Summary, summary) || e == nil && v.staged != review.staged {
				t.Fatal("released public review or plan fingerprint differs", pe)
			}
			if (e == nil) != r.Plan {
				t.Fatal("plan verdict", e)
			}
			if e == nil && (r.Staged != v.staged || (v.ValidateRendered(r.Actual) == nil) != r.Valid) {
				t.Fatal("staged bytes or render verdict differ")
			}
		})
	}
}
func TestPlanRejectsUnselectedChanges(t *testing.T) {
	b := map[string]any{"services": map[string]any{"a": map[string]any{"image": "x:1"}, "b": map[string]any{"image": "x:1"}}}
	p, e := PlanLiteralImages("services: {a: {image: 'x:1'}, b: {image: 'x:1'}}", b, map[string]string{"b": "x:2"})
	if e != nil || p.staged != "services: {a: {image: 'x:1'}, b: {image: \"x:2\"}}" {
		t.Fatal(e)
	}
	sv := b["services"].(map[string]any)
	sv["b"].(map[string]any)["image"] = "x:2"
	if p.ValidateRendered(b) != nil {
		t.Fatal("selected change rejected")
	}
	sv["a"].(map[string]any)["image"] = "x:2"
	if p.ValidateRendered(b) == nil {
		t.Fatal("peer changed through shared input map")
	}
}
