package sshruntime

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"reflect"
	"strings"
)

// ReadOwnedNativeState does not calculate a new deployment target or execute Compose up.
func ReadOwnedNativeState(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any, want runtimeconn.SSHProjectOwner, names []string) (map[string]any, error) {
	var result map[string]any
	_, e := inspectProject(ctx, target, jump, ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		before, rendered, _, e := readOwnedRender(p, owner, want, fs, c)
		if e != nil {
			return e
		}
		engine := "docker"
		if strings.HasPrefix(p.Tool, "podman") {
			engine = "podman"
		}
		read := func(args []string) (string, error) {
			for i, v := range args {
				args[i] = quoteArg(v)
			}
			return c.readCommand("cd " + quoteArg(owner.Directory) + " && " + strings.Join(args, " "))
		}
		result, e = captureNativeBaseline(engine, p.Project, rendered, names, read)
		if e != nil {
			return e
		}
		after, e := readProjectInputs(p, owner, want, fs)
		if e != nil || !reflect.DeepEqual(before.files, after.files) {
			return errProject
		}
		dir, e := fs.RealPath(p.Dir)
		if e != nil || dir != owner.Directory {
			return errProject
		}
		identity, e := c.RuntimeIdentity(ctx, engine)
		if e != nil || identity != want.RuntimeKey {
			return errIdentity
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	return result, nil
}
