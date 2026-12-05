package sshruntime

import (
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"path"
	"strings"
)

// ReadProjectOwner inspects an explicitly configured project. Resolve directory symlinks on the target SFTP server, not relative to the ReleaseTracker process or the jump host.
func ReadProjectOwner(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any) (runtimeconn.SSHProjectOwner, error) {
	return inspectProject(ctx, target, jump, ref, nil)
}

func inspectProject(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any, inspect func(ComposeProject, runtimeconn.SSHProjectOwner, *sftp.Client, *Connection) error) (runtimeconn.SSHProjectOwner, error) {
	return projectSession(ctx, target, jump, ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		if inspect == nil {
			return nil
		}
		return c.readOperation(ctx, func() error { return inspect(p, owner, fs, c) })
	})
}

// Each read or mutation owns its deadline; the parent task owns the pinned session lifetime.
func projectSession(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any, visit func(ComposeProject, runtimeconn.SSHProjectOwner, *sftp.Client, *Connection) error) (runtimeconn.SSHProjectOwner, error) {
	var zero runtimeconn.SSHProjectOwner
	var p ComposeProject
	raw, e := json.Marshal(ref)
	if e != nil || ref["mode"] != "ssh_compose" || json.Unmarshal(raw, &p) != nil {
		return zero, errProject
	}
	if _, e = p.ProjectArgs(false); e != nil {
		return zero, e
	}
	c, e := Connect(ctx, target, jump)
	if e != nil {
		return zero, e
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	var owner runtimeconn.SSHProjectOwner
	var fs *sftp.Client
	defer func() {
		if fs != nil {
			_ = fs.Close()
		}
	}()
	e = c.readOperation(ctx, func() error {
		engine := "docker"
		if strings.HasPrefix(p.Tool, "podman") {
			engine = "podman"
		}
		key, e := c.RuntimeIdentity(ctx, engine)
		if e != nil {
			return e
		}
		fs, e = sftp.NewClient(c.target)
		if e != nil {
			return errIdentity
		}
		dir, e := fs.RealPath(p.Dir)
		if e != nil || !path.IsAbs(dir) || path.Clean(dir) != dir || strings.IndexFunc(dir, func(r rune) bool { return r < 32 }) >= 0 {
			return errIdentity
		}
		st, e := fs.Stat(dir)
		if e != nil || !st.IsDir() {
			return errIdentity
		}
		owner = runtimeconn.SSHProjectOwner{RuntimeKey: key, Project: p.Project, Directory: dir}
		return nil
	})
	if e != nil {
		return zero, e
	}
	if e = ctx.Err(); e != nil {
		return zero, e
	}
	if visit != nil {
		if e = visit(p, owner, fs, c); e != nil {
			return zero, e
		}
	}
	if e = ctx.Err(); e != nil {
		return zero, e
	}
	return owner, nil
}
