package sshruntime

import (
	"context"
	"errors"
	"maps"
	"net"
	"slices"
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
		"success": true,
		"status":  "ok",
		"message": "SSH connection verified",
	}, nil
}

// AnalyzeComposeProject performs read-only Compose inspection over SSH without mutating remote files.
func AnalyzeComposeProject(ctx context.Context, target runtimeconn.Material, proxy *runtimeconn.Material, ref map[string]any) (map[string]any, error) {
	var out map[string]any
	_, err := inspectProject(ctx, target, proxy, ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		inputs, rendered, process, err := readOwnedRender(p, owner, owner, fs, c)
		if err != nil {
			return err
		}
		services, err := p.analyzeServices(inputs, rendered, process)
		if err != nil {
			return err
		}
		out = map[string]any{
			"project":                 p.Project,
			"working_dir":             owner.Directory,
			"tool":                    p.Tool,
			"selected_tool":           p.Tool,
			"requires_tool_selection": false,
			"tools":                   []map[string]any{{"tool": p.Tool, "available": true, "reason": nil}},
			"write_strategy":          p.Strategy,
			"config_files":            p.Config,
			"services":                services,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (p ComposeProject) analyzeServices(inputs SourceInputs, rendered map[string]any, process map[string]string) ([]map[string]any, error) {
	actual, ok := rendered["services"].(map[string]any)
	if !ok {
		return nil, errImagePlan
	}
	type origin struct{ path, expression string }
	origins := map[string]origin{}
	uses := map[string]int{}
	for _, file := range projectPaths(p.Dir, p.Config) {
		raw := inputs.files[file]
		if raw == nil {
			return nil, errImagePlan
		}
		services, err := sourceServices(*raw)
		if err != nil {
			return nil, err
		}
		for i := 0; i < len(services.Content); i += 2 {
			if image := child(services.Content[i+1], "image"); image != nil {
				origins[services.Content[i].Value] = origin{file, image.Value}
			}
		}
		for _, m := range imageVariable.FindAllStringSubmatch(*raw, -1) {
			uses[m[1]+m[4]]++
		}
	}
	var env []envInput
	for _, file := range projectPaths(p.Dir, p.withObservedEnv(inputs).Env) {
		if raw := inputs.files[file]; raw != nil {
			env = append(env, envInput{file, *raw})
		}
	}
	rows := make([]map[string]any, 0, len(actual))
	for _, name := range slices.Sorted(maps.Keys(actual)) {
		svc, _ := actual[name].(map[string]any)
		image, _ := svc["image"].(string)
		if svc["image"] != nil && !validImage(image) {
			return nil, errImagePlan
		}
		row := map[string]any{"service": name, "image": svc["image"], "source": "unresolved", "expression": nil, "variable": nil, "write_file": nil, "safe_to_edit": false, "warnings": []string{}}
		o := origins[name]
		if image == "" || o.expression == "" {
			row["warnings"] = []string{"image_not_explicit_or_build_only"}
		} else if !strings.Contains(o.expression, "$") {
			row["expression"], row["source"], row["write_file"], row["safe_to_edit"] = o.expression, "compose", o.path, image == o.expression
		} else if file, _, _, _, err := dotenvReplacement(uses, o.expression, image, image, env, process); err == nil {
			m := imageVariable.FindStringSubmatch(o.expression)
			row["expression"], row["variable"] = o.expression, m[1]+m[4]
			row["source"], row["write_file"], row["safe_to_edit"] = "env_file", file.path, true
		} else {
			row["warnings"] = []string{"complex_image_expression"}
		}
		rows = append(rows, row)
	}
	return rows, nil
}
