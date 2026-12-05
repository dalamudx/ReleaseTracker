package sshruntime

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"path"
	"strings"
)

// Explicit reconciliation checks the current configuration. No registry request, pull, up, unlock or deployment receipt is issued here.
func checkRecoveryNative(c *Connection, fs *sftp.Client, p ComposeProject, owner, want runtimeconn.SSHProjectOwner, engine string, names map[string]any) error {
	if len(names) == 0 {
		return errIdentity
	}
	inputs, e := readProjectInputs(p, owner, want, fs)
	if e != nil {
		return e
	}
	override := path.Join(p.Dir, ".releasetracker-"+p.Project+".override.yml")
	if len(p.Config) == 0 {
		return errProject
	}
	first := p.Config[0]
	if !path.IsAbs(first) {
		first = path.Join(p.Dir, first)
	}
	if len(p.Env) == 0 && path.Dir(first) != path.Clean(p.Dir) {
		return errProject
	}
	for _, n := range p.Config {
		if !path.IsAbs(n) {
			n = path.Join(p.Dir, n)
		}
		raw := inputs.files[n]
		if raw == nil {
			return errProject
		}
		if _, e = sourceServices(*raw); e != nil {
			return e
		}
	}
	if raw := inputs.files[override]; raw != nil {
		if _, e = sourceServices(*raw); e != nil {
			return e
		}
	}
	args, e := p.ProjectArgs(inputs.files[override] != nil)
	if e != nil {
		return e
	}
	cwd := "cd " + quoteArg(owner.Directory) + " && "
	env, e := c.readCommand(cwd + "env -0")
	if e != nil {
		return e
	}
	for _, v := range strings.Split(env, "\x00") {
		if strings.HasPrefix(v, "COMPOSE_ENV_FILES=") || strings.HasPrefix(v, "COMPOSE_DISABLE_ENV_FILE=") {
			return errProject
		}
	}
	rendered, e := readComposeRender(c, cwd, args)
	if e != nil {
		return e
	}
	services, _ := rendered["services"].(map[string]any)
	read := func(a []string) (string, error) {
		for i, v := range a {
			a[i] = quoteArg(v)
		}
		return c.readCommand(cwd + strings.Join(a, " "))
	}
	for name := range names {
		row, _ := services[name].(map[string]any)
		image, _ := row["image"].(string)
		if !serviceName.MatchString(name) || len(image) > 2048 || !imageName.MatchString(image) {
			return errProject
		}
		count := int64(1)
		v, ok := row["scale"]
		if !ok {
			deploy, _ := row["deploy"].(map[string]any)
			v, ok = deploy["replicas"]
		}
		if ok {
			n, ok := v.(json.Number)
			if !ok {
				return errProject
			}
			count, e = n.Int64()
			if e != nil || count < 1 || count > 64 {
				return errProject
			}
		}
		raw, e := read([]string{engine, "image", "inspect", "--format", "{{.Id}}", image})
		if e != nil {
			return e
		}
		matched, e := verifyNativeReplicas(engine, p.Project, name, strings.TrimSpace(raw), int(count), false, read)
		if e != nil {
			return e
		}
		if !matched {
			return errIdentity
		}
	}
	return nil
}
