package sshruntime

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The actual Compose CLI renders only this private project. Even an unexpected daemon request would reach a nonexistent fixture socket.
func TestOwnedComposeRender(t *testing.T) {
	if os.Getenv("RT_COMPOSE_RENDER") != "1" {
		t.Skip("requires standalone docker-compose binary")
	}
	tmp := os.Getenv("TMPDIR")
	if filepath.Dir(tmp) != "/data/temp" {
		t.Fatal("fixture needs private test TMPDIR")
	}
	dir := t.TempDir()
	p := ComposeProject{Tool: "docker-compose", Project: "rt-render", Dir: dir, Config: []string{"compose.yml"}, Strategy: "source"}
	src := filepath.Join(dir, "compose.yml")
	env := filepath.Join(dir, ".env")
	raw := "services:\n  a:\n    image: nginx:1\n    environment: {OTHER: '${OTHER}'}\n  b:\n    image: nginx:1 # keep\n    labels: [team=ops, releasetracker.io/deployment-id=1]\n"
	dotenv := "OTHER=private-fixture-only\n"
	write := func(path, text string) {
		if e := os.WriteFile(path, []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(src, raw)
	write(env, dotenv)
	ambient := "original-fixture"
	render := func(file string) map[string]any {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "docker-compose", "--project-name", p.Project, "--project-directory", dir, "--env-file", env, "-f", file, "config", "--format", "json")
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "DOCKER_HOST=unix://" + filepath.Join(dir, "absent.sock"), "TMPDIR=" + tmp}
		cmd.Env = append(cmd.Env, "RT_AMBIENT="+ambient)
		b, e := cmd.Output()
		var cfg map[string]any
		if e != nil || json.Unmarshal(b, &cfg) != nil {
			t.Fatal("Compose config did not render the fixture", e)
		}
		return cfg
	}
	markers := map[string]string{"releasetracker.io/managed-by": "fixture", "releasetracker.io/target-id": "target", "releasetracker.io/schema": "1", "releasetracker.io/deployment-id": "42"}
	mark := func(plan LiteralImagePlan, files map[string]*string) (LiteralImagePlan, error) {
		s := preparedSource{project: p, inputs: SourceInputs{files}, plan: plan, rendered: render(src), targets: map[string]string{"b": "nginx:2"}}
		marked, _, err := s.markDeployment(markers)
		return marked, err
	}
	actual := render(src)
	plan, review, e := p.SourcePreview(map[string]*string{src: &raw, env: &dotenv}, actual, map[string]string{"b": "nginx:2"}, map[string]string{})
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(review)
	if strings.Contains(string(b), "private-fixture-only") {
		t.Fatal("public review leaked env")
	}
	stage := filepath.Join(dir, "staged.yml")
	plan, e = mark(plan, map[string]*string{src: &raw, env: &dotenv})
	if e != nil || strings.Count(plan.staged, "releasetracker.io/deployment-id") != 1 || !strings.Contains(plan.staged, "deployment-id=42") {
		t.Fatal("source enrollment", e)
	}
	write(stage, plan.staged)
	if e = plan.ValidateRendered(render(stage)); e != nil {
		t.Fatal("B-only staged render", e)
	}
	write(env, "OTHER=changed-during-review\n")
	if plan.ValidateRendered(render(stage)) == nil {
		t.Fatal("accepted unselected environment change")
	}
	original, e := os.ReadFile(src)
	if e != nil || string(original) != raw {
		t.Fatal("preview changed original source")
	}
	// Re-render a variable-backed image with the real CLI. Only the staged env file should change; A reads a different variable from the same file.
	raw = strings.Replace(raw, "image: nginx:1 # keep", "image: nginx:${TAG} # keep", 1)
	dotenv = "OTHER=private-fixture-only\r\nexport TAG=1\r\n"
	write(src, raw)
	write(env, dotenv)
	baseline := render(src)
	plan, _, e = p.SourcePreview(map[string]*string{src: &raw, env: &dotenv}, baseline, map[string]string{"b": "nginx:2"}, map[string]string{})
	if e != nil || plan.file != env || plan.staged != "OTHER=private-fixture-only\r\nexport TAG=2\r\n" {
		t.Fatal("dotenv scope", e)
	}
	if _, err := mark(plan, map[string]*string{src: &raw, env: &dotenv}); err == nil {
		t.Fatal("allowed enrollment requiring two writes")
	}
	write(env, plan.staged)
	if e = plan.ValidateRendered(render(src)); e != nil {
		t.Fatal("dotenv staged render", e)
	}
	raw = strings.Replace(raw, "${OTHER}", "${TAG}", 1)
	write(src, raw)
	write(env, dotenv)
	if _, _, e = p.SourcePreview(map[string]*string{src: &raw, env: &dotenv}, render(src), map[string]string{"b": "nginx:2"}, map[string]string{}); e == nil {
		t.Fatal("shared runtime variable allowed for B-only deployment")
	}
	// A shared image variable is not an obstacle to an explicit B-only override.
	p.Strategy = "override"
	extra := p.overridePath()
	overrideInputs := map[string]*string{src: &raw, env: &dotenv, extra: nil}
	plan, _, e = p.SourcePreview(overrideInputs, render(src), map[string]string{"b": "nginx:2"}, nil)
	if e != nil || plan.file != extra {
		t.Fatal("override destination", e)
	}
	plan, e = mark(plan, overrideInputs)
	if e != nil {
		t.Fatal("override enrollment", e)
	}
	if _, e = ownedOverride(plan.staged); e != nil {
		t.Fatal("cannot read enrolled override", e)
	}
	write(extra, plan.staged)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker-compose", "--project-name", p.Project, "--env-file", env, "-f", src, "-f", extra, "config", "--format", "json")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "DOCKER_HOST=unix://" + filepath.Join(dir, "absent.sock"), "TMPDIR=" + tmp}
	out, e := cmd.Output()
	var merged map[string]any
	if e != nil || json.Unmarshal(out, &merged) != nil || plan.ValidateRendered(merged) != nil {
		t.Fatal("non-selected service or other configuration changed", e)
	}
	p.Strategy = "source"
	// Identical source bytes and image edits can render different non-image configuration. Public plan_id is not the approval fingerprint.
	raw = "services:\n  a: {image: 'nginx:1'}\n  b:\n    image: nginx:1\n    environment: {SETTING: '${RT_AMBIENT}'}\n"
	write(src, raw)
	inputs := SourceInputs{map[string]*string{src: &raw, env: &dotenv}}
	read := func() (map[string]any, SourceEvidence) {
		t.Helper()
		_, s, h, e := p.ReviewSource([]byte("fixture-only-key"), inputs, render(src), map[string]string{"b": "nginx:2"}, map[string]string{"RT_AMBIENT": ambient})
		if e != nil {
			t.Fatal(e)
		}
		return s, h
	}
	s1, h1 := read()
	ambient = "rotated-fixture"
	s2, h2 := read()
	if s1["plan_id"] != s2["plan_id"] || h1.State == h2.State || h1.Current == h2.Current || h1.Desired == h2.Desired {
		t.Fatal("ambient non-image change not distinguished from a file edit")
	}
}
