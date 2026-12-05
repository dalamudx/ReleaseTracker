package sshruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"regexp"
	"strings"
	"unicode/utf8"
)

var errIdentity = errors.New("runtime_identity_unavailable")
var machineID = regexp.MustCompile(`^[a-fA-F0-9]{32}$`)

// Only call with internally constructed read-only commands on a deadline-bound connection. Never return remote stderr.
func (c *Connection) readCommand(cmd string) (string, error) {
	s, e := c.target.NewSession()
	if e != nil {
		return "", errIdentity
	}
	defer s.Close()
	var out boundedIdentity
	s.Stdout = &out
	if e = s.Run(cmd); e != nil || out.over || !utf8.Valid(out.buf.Bytes()) {
		return "", errIdentity
	}
	return out.buf.String(), nil
}

// RuntimeIdentity reads the daemon identity, not an SSH address or a Compose project name. Cancellation closes this operation's dedicated connection, including a stalled channel open.
func (c *Connection) RuntimeIdentity(ctx context.Context, engine string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.readTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	key, e := runtimeIdentity(engine, c.readCommand)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return key, e
}

type boundedIdentity struct {
	buf  bytes.Buffer
	over bool
}

func (b *boundedIdentity) Write(p []byte) (int, error) {
	if b.over || b.buf.Len()+len(p) > 1<<20 {
		b.over = true
		return len(p), nil
	}
	return b.buf.Write(p)
}
func runtimeIdentity(engine string, read func(string) (string, error)) (string, error) {
	if engine != "docker" && engine != "podman" {
		return "", errIdentity
	}
	raw, e := read(engine + " info --format '{{json .}}'")
	var info map[string]any
	if e != nil || json.Unmarshal([]byte(raw), &info) != nil {
		return "", errIdentity
	}
	var parts []any
	host, h := info["host"].(map[string]any)
	store, s := info["store"].(map[string]any)
	if h && s {
		root, _ := store["graphRoot"].(string)
		remote, ok := host["serviceIsRemote"].(bool)
		if !ok || remote || !strings.HasPrefix(root, "/") {
			return "", errIdentity
		}
		id, e := read("cat /etc/machine-id")
		id = strings.TrimSpace(id)
		if e != nil || !machineID.MatchString(id) {
			return "", errIdentity
		}
		parts = []any{"podman", strings.ToLower(id), root}
	} else {
		id, _ := info["ID"].(string)
		if engine != "docker" || strings.TrimSpace(id) == "" || utf8.RuneCountInString(id) > 256 {
			return "", errIdentity
		}
		parts = []any{"docker", id}
	}
	wire, e := legacyjson.Sorted(parts, false)
	if e != nil {
		return "", errIdentity
	}
	sum := sha256.Sum256([]byte(wire))
	return hex.EncodeToString(sum[:]), nil
}
