package sshruntime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsolatedDeploymentApply(t *testing.T) {
	file := os.Getenv("RT_SSH_HANDSHAKE")
	if file == "" {
		t.Skip("requires dedicated loopback SSH servers")
	}
	if filepath.Base(file) != "access.json" || filepath.Dir(filepath.Dir(file)) != "/data/temp" {
		t.Fatal("invalid fixture path")
	}
	raw, e := os.ReadFile(file)
	if e != nil {
		t.Fatal(e)
	}
	var v struct {
		Target    int
		TargetPin string
	}
	if e = json.Unmarshal(raw, &v); e != nil {
		t.Fatal(e)
	}
	id := int64(5)
	m := runtimeconn.Material{ID: 1, Kind: "ssh", CredentialID: &id, Config: map[string]any{"host": "127.0.0.1", "username": "fixture", "port": v.Target, "host_key": v.TargetPin}, Secrets: map[string]any{"auth_method": "password", "password": "target-only"}}
	bindings := deployplan.BoundServices{"b": {Tag: "2", Selection: "replace_tag_on_current_image", Reference: "tag"}}
	const body = "services:\n  a: {image: 'nginx:1'}\n  b: {image: 'nginx:1'}\n"
	denied := errors.New("checkpoint denied")
	for _, mode := range []string{"source", "override", "denied", "uncertain", "stale", "pull-failed"} {
		t.Run(mode, func(t *testing.T) {
			strategy := "source"
			if mode == "override" {
				strategy = mode
			}
			dir := "/apply-" + mode
			ref := map[string]any{"mode": "ssh_compose", "project": "apply", "working_dir": dir, "config_files": []any{"compose.yml"}, "tool": "docker_compose", "write_strategy": strategy}
			owner, e := ReadProjectOwner(t.Context(), m, nil, ref)
			if e != nil {
				t.Fatal(e)
			}
			visit := func(fn func(*sftp.Client) error) error {
				_, e := projectSession(t.Context(), m, nil, ref, func(_ ComposeProject, _ runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
					return c.writeOperation(t.Context(), func() error { return fn(fs) })
				})
				return e
			}
			calls := 0
			checkpoint := func(ctx context.Context, p deployplan.SSHDeploymentPoint) error {
				calls++
				if p.Owner != owner || p.Evidence.Recovery != "ssh_files" || p.Baseline["kind"] != "ssh_compose" {
					t.Fatal("wrong checkpoint evidence")
				}
				groups, _ := p.Baseline["containers"].(map[string]any)
				if len(groups) != 1 || groups["b"] == nil {
					t.Fatal("baseline contains unbound service")
				}
				if p.NoChange {
					if p.Snapshot != nil {
						t.Fatal("snapshot on no-op")
					}
					return nil
				}
				if p.Snapshot["lock_path"] != owner.LockPath() {
					t.Fatal("missing private snapshot")
				}
				if mode == "denied" {
					return denied
				}
				if mode == "stale" {
					return visit(func(fs *sftp.Client) error {
						f, e := fs.OpenFile(dir+"/compose.yml", os.O_WRONLY|os.O_TRUNC)
						if e != nil {
							return e
						}
						_, e = f.Write([]byte(body + "# external edit\n"))
						return errors.Join(e, f.Close())
					})
				}
				return nil
			}
			markers := map[string]string{"releasetracker.io/managed-by": "fixture", "releasetracker.io/target-id": "target", "releasetracker.io/schema": "1", "releasetracker.io/deployment-id": "42"}
			result, e := ApplyOwnedDeployment(t.Context(), m, nil, ref, owner, []byte("fixture-only-signing-key"), bindings, markers, checkpoint)
			success := mode == "source" || mode == "override"
			if success {
				if e != nil || result.Skipped || result.ReadinessContext["deferred"] != true {
					t.Fatal(result.Skipped, e)
				}
				result, e = ApplyOwnedDeployment(t.Context(), m, nil, ref, owner, []byte("fixture-only-signing-key"), bindings, markers, checkpoint)
				if e != nil || !result.Skipped || calls != 2 {
					t.Fatal("repeat did not skip", calls, e)
				}
			} else if e == nil {
				t.Fatal("accepted failed mutation")
			}
			if mode == "denied" && !errors.Is(e, denied) {
				t.Fatal(e)
			}
			if mode == "pull-failed" && calls != 0 {
				t.Fatal("checkpoint after failed pull")
			}
			if !success && mode != "pull-failed" && calls != 1 {
				t.Fatal("replayed checkpoint", calls)
			}
			if e = visit(func(fs *sftp.Client) error {
				contents, e := readInput(fs, dir+"/compose.yml", false)
				if e != nil {
					return e
				}
				if contents == nil || !strings.Contains(*contents, "a: {image: 'nginx:1'}") {
					t.Fatal("unbound service changed")
				}
				if (mode == "denied" || mode == "pull-failed" || mode == "override") && *contents != body {
					t.Fatal("unexpected source edit")
				}
				if mode == "stale" && *contents != body+"# external edit\n" {
					t.Fatal("overwrote external edit")
				}
				_, e = fs.Stat(owner.LockPath())
				retained := mode == "uncertain" || mode == "stale"
				if retained && e != nil || !retained && !errors.Is(e, os.ErrNotExist) {
					t.Fatal("wrong lock retention", e)
				}
				state, e := readInput(fs, dir+"/state.json", false)
				if e != nil {
					return e
				}
				var counts map[string]int
				if e = json.Unmarshal([]byte(*state), &counts); e != nil {
					return e
				}
				up := 0
				if success || mode == "uncertain" {
					up = 1
				}
				pull := 1
				if success {
					pull = 2
				}
				if counts["up"] != up || counts["pull"] != pull {
					t.Fatal("unexpected command counts", counts)
				}
				return nil
			}); e != nil {
				t.Fatal(e)
			}
		})
	}
}
