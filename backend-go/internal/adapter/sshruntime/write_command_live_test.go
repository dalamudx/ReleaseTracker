package sshruntime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsolatedWriteCommand(t *testing.T) {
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
	m := runtimeconn.Material{ID: 1, Kind: "ssh", CredentialID: &id, Config: map[string]any{"host": "127.0.0.1", "username": "fixture", "port": v.Target, "host_key": v.TargetPin, "operation_policy": map[string]any{"write_timeout_seconds": 1}}, Secrets: map[string]any{"auth_method": "password", "password": "target-only"}}
	for _, mode := range []string{"ok", "failed", "uncertain", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			c, e := Connect(t.Context(), m, nil)
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			started := time.Now()
			e = c.writeCommand(t.Context(), "/mutation-fixture", []string{"fixture-write", mode})
			switch mode {
			case "ok":
				if e != nil {
					t.Fatal(e)
				}
			case "timeout":
				if !errors.Is(e, context.DeadlineExceeded) || time.Since(started) > 4*time.Second {
					t.Fatal("timeout not bounded", e)
				}
			default:
				if !errors.Is(e, errWriteCommand) || e.Error() != "ssh_write_failed_check_remote_host" {
					t.Fatal("remote output exposed or lost acknowledgement accepted", e)
				}
			}
		})
	}
	t.Run("write-outlives-read-deadline", func(t *testing.T) {
		m.Config["operation_policy"] = map[string]any{"read_timeout_seconds": 1, "write_timeout_seconds": 3}
		ref := map[string]any{"mode": "ssh_compose", "project": "fileonly", "working_dir": "/fileonly", "config_files": []string{"compose.yml"}, "tool": "docker_compose", "write_strategy": "source"}
		calls := 0
		owner, e := projectSession(t.Context(), m, nil, ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, _ *sftp.Client, c *Connection) error {
			if owner.Directory != "/fileonly" || p.Project != "fileonly" {
				t.Fatal("wrong project")
			}
			calls++
			return c.writeCommand(t.Context(), "/mutation-fixture", []string{"fixture-write", "slow"})
		})
		if e != nil || calls != 1 || owner.Directory != "/fileonly" {
			t.Fatal(calls, e)
		}
	})
}
