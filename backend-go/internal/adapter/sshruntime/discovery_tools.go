package sshruntime

import (
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"golang.org/x/crypto/ssh"
	"regexp"
	"strings"
	"unicode/utf8"
)

type ToolProbe = runtimeconn.ToolProbe
type probeResult struct {
	out, stderr string
	ok          bool
}
type probeCommand func(string) (probeResult, error)

func (c *Connection) probeCommand(cmd string) (probeResult, error) {
	s, e := c.target.NewSession()
	if e != nil {
		return probeResult{}, errIdentity
	}
	defer s.Close()
	var out, stderr boundedIdentity
	s.Stdout = &out
	s.Stderr = &stderr
	e = s.Run(cmd)
	var exit *ssh.ExitError
	if e != nil && !errors.As(e, &exit) || out.over || stderr.over || !utf8.Valid(out.buf.Bytes()) || !utf8.Valid(stderr.buf.Bytes()) {
		return probeResult{}, errIdentity
	}
	return probeResult{out.buf.String(), stderr.buf.String(), e == nil}, nil
}

var providerPath = regexp.MustCompile(`Executing external compose provider\s+["']([^"'\r\n]+)["']`)
var podmanVersion = regexp.MustCompile(`(?im)^\s*podman-compose\s+version\s+\S+`)

func probeTools(read probeCommand) []ToolProbe {
	probes := []ToolProbe{{Name: "docker_compose", Engine: "docker"}, {Name: "docker-compose", Engine: "docker"}, {Name: "podman_compose", Engine: "podman"}, {Name: "podman-compose", Engine: "podman"}}
	versions := map[string]probeResult{}
	up := map[string]bool{}
	for i := range probes {
		p := &probes[i]
		cmd := strings.ReplaceAll(p.Name, "_", " ")
		v, e := read(cmd + " version")
		versions[p.Name] = v
		if v.ok && e == nil {
			if _, ok := up[p.Engine]; !ok {
				info, e := read(p.Engine + " info")
				up[p.Engine] = e == nil && info.ok
			}
			p.Available = up[p.Engine]
		}
		if !p.Available {
			why := "tool_or_engine_unavailable"
			p.Reason = &why
		}
	}
	if !probes[3].Available {
		return probes
	}
	for _, i := range []int{2, 0} {
		p := &probes[i]
		if !p.Available {
			continue
		}
		v := versions[p.Name]
		m := providerPath.FindStringSubmatch(v.stderr)
		if len(m) == 0 && podmanVersion.MatchString(v.out) {
			v, e := read("env PODMAN_COMPOSE_WARNING_LOGS=true " + strings.ReplaceAll(p.Name, "_", " ") + " version")
			if e != nil || !v.ok {
				continue
			}
			m = providerPath.FindStringSubmatch(v.stderr)
		}
		if len(m) != 2 || !strings.HasPrefix(m[1], "/") || hasControl(m[1]) {
			continue
		}
		v, e := read("sh -c 'command -v podman-compose'")
		resolved := strings.TrimSpace(v.out)
		if e != nil || !v.ok || !strings.HasPrefix(resolved, "/") || hasControl(resolved) {
			continue
		}
		same := resolved == m[1]
		if !same {
			v, e = read("readlink -f -- " + quoteArg(resolved) + " " + quoteArg(m[1]))
			paths := lines(v.out)
			same = e == nil && v.ok && len(paths) == 2 && strings.HasPrefix(paths[0], "/") && paths[0] == paths[1]
		}
		if same {
			p.Alias = "podman-compose"
			p.Engine = "podman"
		}
	}
	return probes
}
func toolChoices(tools []ToolProbe, engine string) []string {
	names := []string{}
	for _, p := range tools {
		if p.Available && p.Engine == engine && p.Alias == "" {
			names = append(names, p.Name)
		}
	}
	return names
}
