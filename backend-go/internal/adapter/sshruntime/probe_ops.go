package sshruntime

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// DiscoverHostKey performs an explicit host-key probe without trusting or persisting the key.
func DiscoverHostKey(ctx context.Context, host string, port int) (map[string]any, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, errors.New("SSH host is required")
	}
	if port <= 0 {
		port = 22
	}
	if port > 65535 {
		return nil, errors.New("SSH port must be between 1 and 65535")
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	var captured ssh.PublicKey
	stopErr := errors.New("host_key_captured")
	cfg := &ssh.ClientConfig{
		User:    "probe",
		Timeout: 10 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			captured = key
			return stopErr
		},
	}
	_, _, _, _ = ssh.NewClientConn(conn, addr, cfg)
	if captured == nil {
		return nil, errors.New("failed to capture remote SSH host key")
	}
	authorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(captured)))
	return map[string]any{
		"host":        host,
		"port":        port,
		"key_type":    captured.Type(),
		"host_key":    authorized,
		"fingerprint": ssh.FingerprintSHA256(captured),
	}, nil
}

// TestConnection verifies SSH handshake and authentication using pinned host keys.
func TestConnection(ctx context.Context, target runtimeconn.Material, proxy *runtimeconn.Material) (map[string]any, error) {
	c, err := Connect(ctx, target, proxy)
	if err != nil {
		return nil, err
	}
	_ = c.Close()
	return map[string]any{
		"ok":      true,
		"status":  "ok",
		"message": "SSH connection verified",
	}, nil
}

// AnalyzeComposeProject performs read-only Compose inspection over SSH without mutating remote files.
func AnalyzeComposeProject(ctx context.Context, target runtimeconn.Material, proxy *runtimeconn.Material, ref map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := inspectProject(ctx, target, proxy, ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		_, rendered, _, err := readOwnedRender(p, owner, owner, fs, c)
		if err != nil {
			return err
		}
		services := map[string]any{}
		if rawSvc, ok := rendered["services"].(map[string]any); ok {
			for name, v := range rawSvc {
				if m, ok := v.(map[string]any); ok {
					img, _ := m["image"].(string)
					services[name] = map[string]any{"image": img}
				}
			}
		}
		out = map[string]any{
			"project":        p.Project,
			"working_dir":    owner.Directory,
			"tool":           p.Tool,
			"write_strategy": p.Strategy,
			"config_files":   p.Config,
			"services":       services,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
