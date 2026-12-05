package sshruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsolatedHandshake(t *testing.T) {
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
		Target, Jump            int
		TargetPin, JumpPin, Key string
	}
	if json.Unmarshal(raw, &v) != nil || v.Target < 1 || v.Jump < 1 {
		t.Fatal("invalid fixture")
	}
	id := int64(5)
	material := func(port int, pin, pw string, n int64) runtimeconn.Material {
		return runtimeconn.Material{ID: n, Kind: "ssh", CredentialID: &id, Config: map[string]any{"host": "127.0.0.1", "username": "fixture", "port": port, "host_key": pin}, Secrets: map[string]any{"auth_method": "password", "password": pw}}
	}
	target, jump := material(v.Target, v.TargetPin, "target-only", 1), material(v.Jump, v.JumpPin, "jump-only", 2)
	jump.Config["allow_proxy"] = true
	for _, mode := range []string{"direct", "private-key", "wrong-passphrase", "jump", "wrong-target-pin", "wrong-proxy-pin", "missing-pin", "wrong-password", "implicit-proxy", "proxy-disabled", "chained-proxy"} {
		t.Run(mode, func(t *testing.T) {
			m := target
			m.Config = maps.Clone(m.Config)
			m.Secrets = maps.Clone(m.Secrets)
			j := jump
			j.Config = maps.Clone(j.Config)
			var p *runtimeconn.Material
			var want error
			switch mode {
			case "direct":
			case "private-key", "wrong-passphrase":
				m.Secrets = map[string]any{"private_key": v.Key, "auth_method": "private_key", "passphrase": "synthetic-passphrase"}
				if mode == "wrong-passphrase" {
					m.Secrets["passphrase"] = "wrong"
					want = ErrConfig
				}
			case "jump", "wrong-proxy-pin", "proxy-disabled", "chained-proxy", "implicit-proxy":
				m.Config["proxy_connection_id"] = j.ID
				p = &j
				if mode == "wrong-proxy-pin" {
					j.Config["host_key"] = v.TargetPin
					want = ErrPinMismatch
				}
				if mode == "proxy-disabled" {
					j.Config["allow_proxy"] = false
					want = ErrProxy
				}
				if mode == "chained-proxy" {
					j.Config["proxy_connection_id"] = 8
					want = ErrProxy
				}
				if mode == "implicit-proxy" {
					p = nil
					want = ErrProxy
				}
			case "wrong-target-pin":
				m.Config["host_key"] = v.JumpPin
				want = ErrPinMismatch
			case "missing-pin":
				delete(m.Config, "host_key")
				want = ErrPinRequired
			case "wrong-password":
				m.Secrets["password"] = "invalid"
				want = ErrAuth
			}
			c, e := Connect(t.Context(), m, p)
			if !errors.Is(e, want) {
				t.Fatal("handshake outcome", e, want)
			}
			if c != nil {
				if strings.Contains(fmt.Sprint(c), "only") {
					t.Fatal("sensitive diagnostic")
				}
				if mode == "jump" || mode == "direct" {
					ref := map[string]any{"mode": "ssh_compose", "working_dir": "/linked", "project": "bound", "config_files": []string{"compose.yml"}, "tool": "docker_compose", "write_strategy": "source"}
					key, e := c.RuntimeIdentity(t.Context(), "docker")
					if e != nil {
						t.Fatal(e)
					}
					owner := runtimeconn.SSHProjectOwner{RuntimeKey: key, Project: "bound", Directory: "/real"}
					v, e := ReadSourceInputs(t.Context(), m, p, ref, owner)
					if e != nil || len(v.files) != 2 || v.files["/linked/.env"] != nil || *v.files["/linked/compose.yml"] != "services: {}\r\n" {
						t.Fatal("owned source input read", e)
					}
					for _, name := range []string{"missing.env", "bad.env", "large.env", "bad-utf8.env", "subdir/peer"} {
						ref["env_files"] = []string{name}
						if v, e = ReadSourceInputs(t.Context(), m, p, ref, owner); e == nil || v.files != nil {
							t.Fatal("unsafe input returned", name)
						}
					}
					ref["env_files"] = []string{"private.env"}
					v, e = ReadSourceInputs(t.Context(), m, p, ref, owner)
					if e != nil || *v.files["/linked/private.env"] != "fixture-only" {
						t.Fatal("explicit env not read", e)
					}
					ref["config_files"] = []string{"bound.yml"}
					delete(ref, "env_files")
					projects, err := DiscoverProjects(t.Context(), m, p)
					if err != nil || len(projects.Items) != 1 || !projects.Items[0].Verified || projects.Items[0].Project != "bound" {
						t.Fatal("discovery over pinned SSH", err)
					}
					ref["discovery_id"] = projects.Items[0].ID
					ref["env_files"] = []string{"private.env"}
					if _, err = PreviewOwnedSource(t.Context(), m, p, ref, owner, []byte("fixture"), deployplan.BoundServices{}); !errors.Is(err, errDiscovery) {
						t.Fatal("discovery accepted changed environment", err)
					}
					delete(ref, "env_files")
					preview, e := PreviewOwnedSource(t.Context(), m, p, ref, owner, []byte("private-key-fixture"), deployplan.BoundServices{"b": {Tag: "2", Selection: "replace_tag_on_current_image", Reference: "tag"}})
					if e != nil || len(preview.Evidence.State) != 64 || len(preview.Evidence.Desired) != 64 {
						t.Fatal("owned live preview", e)
					}
					wire, _ := json.Marshal(preview)
					if strings.Contains(string(wire), "private-synthetic-value") {
						t.Fatal("private render disclosed")
					}
					ref["write_strategy"] = "override"
					_, e = inspectProject(t.Context(), m, p, ref, func(project ComposeProject, observed runtimeconn.SSHProjectOwner, fs *sftp.Client, _ *Connection) error {
						src := "/linked/bound.yml"
						override := "/linked/.releasetracker-bound.override.yml"
						h := fileHash("services: {a: {image: 'nginx:1'}, b: {image: 'nginx:1'}}\n")
						snap := recoveryFiles{Inputs: map[string]*string{src: &h, "/linked/.env": nil, override: nil}, Changes: []savedFileChange{{Path: override, After: fileHash("services: {b: {image: \"nginx:2\"}}\n")}}, Token: strings.Repeat("a", 32), LockPath: projectLockPath(owner.Directory, project.Project)}
						result, e := inspectRecoveryFiles(fs, project, observed, owner, snap, "restore_files")
						if e != nil || result.change == nil || result.change.Path != override || result.change.Before != nil || result.checkRuntime {
							t.Fatal("incorrect override recovery preflight", e)
						}
						snap.Token = strings.Repeat("b", 32)
						if _, e = inspectRecoveryFiles(fs, project, observed, owner, snap, "verify_and_unlock"); e == nil {
							t.Fatal("foreign lock accepted")
						}
						return nil
					})
					if e != nil {
						t.Fatal(e)
					}
					ref["write_strategy"] = "source"
					owner.Project = "another"
					if v, e = ReadSourceInputs(t.Context(), m, p, ref, owner); e == nil || v.files != nil {
						t.Fatal("wrong project read")
					}
					for _, engine := range []string{"docker", "podman"} {
						key, e := c.RuntimeIdentity(t.Context(), engine)
						if e != nil || len(key) != 64 {
							t.Fatal("runtime identity via pinned SSH", e)
						}
					}
				}
				c.Close()
			}
		})
	}
	t.Run("cancellation", func(t *testing.T) {
		ln, e := net.Listen("tcp", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		defer ln.Close()
		accepted := make(chan struct{})
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			c, e := ln.Accept()
			if e != nil {
				return
			}
			defer c.Close()
			close(accepted)
			_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
			buf := make([]byte, 512)
			for {
				if _, e = c.Read(buf); e != nil {
					return
				}
			}
		}()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m := target
		m.Config = maps.Clone(m.Config)
		m.Config["port"] = ln.Addr().(*net.TCPAddr).Port
		done := make(chan error, 1)
		go func() { _, e := Connect(ctx, m, nil); done <- e }()
		select {
		case <-accepted:
			cancel()
		case <-time.After(2 * time.Second):
			t.Fatal("no fixture connection")
		}
		if e := <-done; !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
		<-finished
	})
}
func TestSSHNoAmbientFallback(t *testing.T) {
	id := int64(1)
	m := runtimeconn.Material{ID: 1, Kind: "ssh", CredentialID: &id, Config: map[string]any{"host": "127.0.0.1", "username": "fixture"}}
	if _, e := Connect(t.Context(), m, nil); e != ErrPinRequired {
		t.Fatal("missing host key permitted", e)
	}
	m.Config["host"] = "user@example.invalid"
	if _, e := Connect(t.Context(), m, nil); e != ErrConfig {
		t.Fatal(e)
	}
}
