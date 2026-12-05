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
	ctx, cancel := context.WithTimeout(ctx, c.readTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	engine := "docker"
	if strings.HasPrefix(p.Tool, "podman") {
		engine = "podman"
	}
	key, e := c.RuntimeIdentity(ctx, engine)
	if e != nil {
		return zero, e
	}
	fs, e := sftp.NewClient(c.target)
	if e != nil {
		return zero, errIdentity
	}
	defer fs.Close()
	dir, e := fs.RealPath(p.Dir)
	if e != nil || !path.IsAbs(dir) || path.Clean(dir) != dir || strings.IndexFunc(dir, func(r rune) bool { return r < 32 }) >= 0 {
		return zero, errIdentity
	}
	st, e := fs.Stat(dir)
	if e != nil || !st.IsDir() {
		return zero, errIdentity
	}
	if e = ctx.Err(); e != nil {
		return zero, e
	}
	owner := runtimeconn.SSHProjectOwner{RuntimeKey: key, Project: p.Project, Directory: dir}
	if inspect != nil {
		if e := inspect(p, owner, fs, c); e != nil {
			return zero, e
		}
	}
	if e := ctx.Err(); e != nil {
		return zero, e
	}
	return owner, nil
}
