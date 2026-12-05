package sshruntime

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrivateStageRender(t *testing.T) {
	if os.Getenv("RT_COMPOSE_RENDER") != "1" {
		t.Skip("requires isolated Compose CLI")
	}
	if filepath.Dir(os.Getenv("TMPDIR")) != "/data/temp" {
		t.Fatal("isolated TMPDIR required")
	}
	for _, mode := range []string{"source", "dotenv", "override"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			p := ComposeProject{Project: "fixture", Tool: "docker-compose", Dir: dir, Config: []string{"stack.yml"}, Strategy: "source"}
			src, dot := filepath.Join(dir, "stack.yml"), filepath.Join(dir, ".env")
			body := "services:\n  a:\n    image: nginx:1\n    volumes: ['./data:/data']\n  b:\n    image: nginx:1\n"
			if mode == "dotenv" {
				body = strings.TrimSuffix(body, "nginx:1\n") + "nginx:${TAG}\n"
			}
			env := "TAG=1\n"
			in := SourceInputs{map[string]*string{src: &body, dot: &env}}
			if mode == "override" {
				p.Strategy = mode
				in.files[p.overridePath()] = nil
			}
			write := func(f, s string) {
				t.Helper()
				if e := os.WriteFile(f, []byte(s), 0600); e != nil {
					t.Fatal(e)
				}
			}
			write(src, body)
			write(dot, env)
			render := func(args []string) map[string]any {
				t.Helper()
				cmd := exec.CommandContext(t.Context(), args[0], append(args[1:], "config", "--format", "json")...)
				cmd.Dir = dir
				cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + dir, "HOME=" + dir, "DOCKER_HOST=unix://" + filepath.Join(dir, "absent.sock")}
				b, e := cmd.Output()
				var obj map[string]any
				if e != nil || json.Unmarshal(b, &obj) != nil {
					t.Fatal("fixture compose config", e)
				}
				return obj
			}
			args, e := p.renderArgs(in)
			if e != nil {
				t.Fatal(e)
			}
			plan, _, e := p.SourcePreview(in.files, render(args), map[string]string{"b": "nginx:2"}, map[string]string{})
			if e != nil {
				t.Fatal(e)
			}
			lock := projectLockPath(dir, p.Project)
			if e = os.Mkdir(lock, 0700); e != nil {
				t.Fatal(e)
			}
			tmp := filepath.Join(lock, ".stage-"+strings.Repeat("a", 32))
			write(tmp, plan.staged)
			staged, e := p.stagedArgs(in, plan, tmp, lock)
			if e != nil || plan.ValidateRendered(render(staged)) != nil {
				t.Fatal("staged config affected peer, path or target", e)
			}
			if _, e = p.stagedArgs(in, plan, src, lock); e == nil {
				t.Fatal("accepted unrelated staging path")
			}
			if b, e := os.ReadFile(src); e != nil || string(b) != body {
				t.Fatal("changed live configuration")
			}
		})
	}
}
