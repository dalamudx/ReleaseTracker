package sshruntime

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"reflect"
	"strings"
)

func readOwnedRender(p ComposeProject, owner, want runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) (before SourceInputs, rendered map[string]any, process map[string]string, e error) {
	e = func() error {
		var e error
		before, e = readProjectInputs(p, owner, want, fs)
		if e != nil {
			return e
		}
		args, e := p.renderArgs(before)
		if e != nil {
			return e
		}
		for _, src := range projectPaths(p.Dir, p.Config) {
			raw := before.files[src]
			if raw == nil {
				return errProject
			}
			if _, e := sourceServices(*raw); e != nil {
				return e
			}
		}
		if override := before.files[p.overridePath()]; override != nil {
			if _, e := ownedOverride(*override); e != nil {
				return e
			}
		}
		cwd := "cd " + quoteArg(owner.Directory) + " && "
		env, e := c.readCommand(cwd + "env -0")
		if e != nil {
			return e
		}
		process = map[string]string{}
		for _, entry := range strings.Split(env, "\x00") {
			k, _, ok := strings.Cut(entry, "=")
			if ok {
				process[k] = ""
			}
		}
		for _, k := range []string{"COMPOSE_ENV_FILES", "COMPOSE_DISABLE_ENV_FILE"} {
			if _, ok := process[k]; ok {
				return errImagePlan
			}
		}
		rendered, e = readComposeRender(c, cwd, args)
		if e != nil {
			return e
		}
		after, e := readProjectInputs(p, owner, want, fs)
		if e != nil {
			return e
		}
		dir, e := fs.RealPath(p.Dir)
		if e != nil || dir != owner.Directory || !reflect.DeepEqual(before.files, after.files) {
			return errProject
		}
		return nil
	}()
	return
}
