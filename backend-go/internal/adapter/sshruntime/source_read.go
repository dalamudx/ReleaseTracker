package sshruntime

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"io"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

// SourceInputs remain private. A successful read is not a lease on the remote files: re-read and compare fingerprints at the mutation boundary.
type SourceInputs struct{ files map[string]*string }

func (SourceInputs) String() string     { return "SSH Compose inputs (private)" }
func (p SourceInputs) GoString() string { return p.String() }

// ReadSourceInputs uses the same SSH connection for daemon identity and configured files. Do not read file contents until the canonical project matches the database reservation.
func ReadSourceInputs(ctx context.Context, target runtimeconn.Material, jump *runtimeconn.Material, ref map[string]any, want runtimeconn.SSHProjectOwner) (SourceInputs, error) {
	var inputs SourceInputs
	_, e := inspectProject(ctx, target, jump, ref, func(p ComposeProject, owner runtimeconn.SSHProjectOwner, fs *sftp.Client, _ *Connection) error {
		var err error
		if p.Strategy != "source" {
			return errProject
		}
		inputs, err = readProjectInputs(p, owner, want, fs)
		return err
	})
	if e != nil {
		return SourceInputs{}, e
	}
	return inputs, nil
}

// Pin an observed implicit .env in the Compose argv, just like the release. Empty is present; nil means missing.
func (p ComposeProject) renderArgs(in SourceInputs) ([]string, error) {
	return p.withObservedEnv(in).ProjectArgs(in.files[p.overridePath()] != nil)
}
func (p ComposeProject) withObservedEnv(in SourceInputs) ComposeProject {
	if len(p.Env) == 0 && in.files[path.Join(p.Dir, ".env")] != nil {
		p.Env = []string{".env"}
	}
	return p
}
func readProjectInputs(p ComposeProject, owner, want runtimeconn.SSHProjectOwner, fs *sftp.Client) (SourceInputs, error) {
	if owner != want {
		return SourceInputs{}, errProject
	}
	files := make(map[string]*string)
	dir := path.Clean(p.Dir)
	env := p.Env
	if len(env) == 0 {
		env = []string{".env"}
	}
	names := append(append([]string(nil), p.Config...), env...)
	if p.Strategy == "override" {
		names = append(names, ".releasetracker-"+p.Project+".override.yml")
	}
	for i, n := range names {
		logical := path.Clean(n)
		if !path.IsAbs(n) {
			logical = path.Join(dir, n)
		}
		if _, dup := files[logical]; dup {
			return SourceInputs{}, errProject
		}
		rel := strings.TrimPrefix(logical, strings.TrimSuffix(dir, "/")+"/")
		if rel == "" || rel == "." || path.IsAbs(rel) || strings.HasPrefix(rel, "../") {
			return SourceInputs{}, errProject
		}
		physical := path.Join(owner.Directory, rel)
		parent, e := fs.RealPath(path.Dir(physical))
		if e != nil || parent != path.Dir(physical) {
			return SourceInputs{}, errProject
		}
		v, e := readInput(fs, physical, i >= len(p.Config) && (len(p.Env) == 0 || i == len(p.Config)+len(env)))
		if e != nil {
			return SourceInputs{}, e
		}
		files[logical] = v
	}
	return SourceInputs{files}, nil
}
func readInput(fs *sftp.Client, name string, optional bool) (*string, error) {
	const max = 1 << 20
	st, e := fs.Lstat(name)
	if optional && errors.Is(e, os.ErrNotExist) {
		return nil, nil
	}
	if e != nil || !st.Mode().IsRegular() || st.Size() < 0 || st.Size() > max {
		return nil, errProject
	}
	f, e := fs.Open(name)
	if e != nil {
		return nil, errProject
	}
	defer f.Close()
	opened, e := f.Stat()
	if e != nil || !opened.Mode().IsRegular() || opened.Size() != st.Size() {
		return nil, errProject
	}
	buf, e := io.ReadAll(io.LimitReader(f, max+1))
	if e != nil || int64(len(buf)) != st.Size() || !utf8.Valid(buf) {
		return nil, errProject
	}
	real, e := fs.RealPath(name)
	if e != nil || real != name {
		return nil, errProject
	}
	text := string(buf)
	return &text, nil
}
