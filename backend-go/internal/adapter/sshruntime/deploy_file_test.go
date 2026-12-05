package sshruntime

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"os"
	"strings"
	"testing"
	"time"
)

func testForwardFiles(t *testing.T, fs *sftp.Client, c *Connection, p ComposeProject, owner runtimeconn.SSHProjectOwner, token string) {
	t.Helper()
	ctx := t.Context()
	oldRead, oldWrite := c.readTimeout, c.writeTimeout
	c.readTimeout, c.writeTimeout = time.Second, time.Second
	defer func() { c.readTimeout, c.writeTimeout = oldRead, oldWrite }()
	p.Config = []string{"forward.yml"}
	f := p.Dir + "/forward.yml"
	body := "services:\n  a: {image: 'nginx:1'}\n  b: {image: 'nginx:1'}\n"
	write := func(v string) {
		t.Helper()
		file, e := fs.OpenFile(f, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = file.Write([]byte(v)); e != nil {
			t.Fatal(e)
		}
		if e = file.Chmod(0640); e != nil {
			t.Fatal(e)
		}
		if e = file.Close(); e != nil {
			t.Fatal(e)
		}
	}
	check := func(file, want string) {
		t.Helper()
		v, e := readInput(fs, file, false)
		if e != nil || v == nil || *v != want {
			t.Fatal("unexpected file content", file, e)
		}
	}
	write(body)
	for _, mode := range []string{"source", "override"} {
		p.Strategy = mode
		write(body)
		in, e := readProjectInputs(p, owner, owner, fs)
		if e != nil {
			t.Fatal(e)
		}
		args, e := p.renderArgs(in)
		if e != nil {
			t.Fatal(e)
		}
		v, e := readComposeRender(c, "cd '/fileonly' && ", args)
		if e != nil {
			t.Fatal(e)
		}
		plan, _, e := p.SourcePreview(in.files, v, map[string]string{"b": "nginx:2"}, nil)
		if e != nil {
			t.Fatal(e)
		}
		install := func(fn func(context.Context) error) error {
			return installReviewedFile(ctx, fs, c, p, owner, token, in, plan, fn)
		}
		denied := errors.New("checkpoint denied")
		if e := install(func(context.Context) error { return denied }); !errors.Is(e, denied) {
			t.Fatal("expected checkpoint rejection", e)
		}
		check(f, body)
		if e := install(func(context.Context) error { write(body + "# external edit\n"); return nil }); e == nil {
			t.Fatal("overwrote concurrent edit")
		}
		check(f, body+"# external edit\n")
		write(body)
		if e = install(func(ctx context.Context) error {
			// Database admission and image pulls must not inherit a completed file-read deadline.
			select {
			case <-time.After(1200 * time.Millisecond):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}); e != nil {
			t.Fatal(mode, e)
		}
		check(plan.file, plan.staged)
		if mode == "override" {
			check(f, body)
			if e = fs.Remove(plan.file); e != nil {
				t.Fatal(e)
			}
		} else if !strings.Contains(plan.staged, "a: {image: 'nginx:1'}") {
			t.Fatal("modified unbound service")
		}
		st, e := fs.Stat(f)
		if e != nil || st.Mode().Perm() != 0640 {
			t.Fatal("source permission changed", e)
		}
	}
	if e := fs.Remove(f); e != nil {
		t.Fatal(e)
	}
}
