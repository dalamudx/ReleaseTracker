package sshruntime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOwnedFileRestore(t *testing.T) {
	fixture := os.Getenv("RT_SSH_HANDSHAKE")
	if fixture == "" {
		t.Skip("isolated SSH server required")
	}
	if filepath.Base(fixture) != "access.json" || filepath.Dir(filepath.Dir(fixture)) != "/data/temp" {
		t.Fatal("fixture scope")
	}
	var v struct {
		Target    int
		TargetPin string
	}
	b, e := os.ReadFile(fixture)
	if e != nil || json.Unmarshal(b, &v) != nil {
		t.Fatal("fixture")
	}
	id := int64(1)
	m := runtimeconn.Material{ID: 1, Kind: "ssh", CredentialID: &id, Config: map[string]any{"host": "127.0.0.1", "username": "fixture", "port": v.Target, "host_key": v.TargetPin}, Secrets: map[string]any{"auth_method": "password", "password": "target-only"}}
	ref := map[string]any{"mode": "ssh_compose", "tool": "docker_compose", "working_dir": "/fileonly", "project": "fileonly", "write_strategy": "source", "config_files": []string{"compose.yml"}}
	owner, e := ReadProjectOwner(t.Context(), m, nil, ref)
	if e != nil {
		t.Fatal(e)
	}
	_, e = inspectProject(t.Context(), m, nil, ref, func(p ComposeProject, actual runtimeconn.SSHProjectOwner, fs *sftp.Client, c *Connection) error {
		if actual != owner {
			return errProject
		}
		// An unrelated fixture project starts unlocked. Competing and stale owners cannot clear its lock.
		newOwner := actual
		newOwner.Project = "fresh"
		key, e := acquireProjectLock(c, fs, newOwner)
		if e != nil || !lockToken.MatchString(key) {
			t.Fatal("acquire isolated project lock", e)
		}
		lock := projectLockPath(newOwner.Directory, newOwner.Project)
		if _, e = acquireProjectLock(c, fs, newOwner); e == nil {
			t.Fatal("second owner admitted")
		}
		if e = releaseProjectLock(fs, lock, strings.Repeat("0", 32)); e == nil {
			t.Fatal("stale owner unlocked project")
		}
		if _, e := stageFile(fs, lock, strings.Repeat("0", 32), "not authorized", nil); e == nil {
			t.Fatal("stale owner staged a file")
		}
		tmp, e := stageFile(fs, lock, key, "new override\r\n", nil)
		if e != nil {
			t.Fatal("stage", e)
		}
		staged, e := readInput(fs, tmp, false)
		if e != nil || *staged != "new override\r\n" {
			t.Fatal("partial stage", e)
		}
		st, e := fs.Stat(tmp)
		if e != nil || st.Mode().Perm() != 0600 {
			t.Fatal("new stage not private", e)
		}
		if e = releaseProjectLock(fs, lock, key); e == nil {
			t.Fatal("released a lock with private staging files")
		}
		if e = fs.Remove(tmp); e != nil {
			t.Fatal(e)
		}
		if e = releaseProjectLock(fs, lock, key); e != nil {
			t.Fatal("release owned lock", e)
		}
		if _, e = fs.Lstat(lock); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("owned lock not removed")
		}
		f := "/fileonly/compose.yml"
		old := "# précédent\r\nservices: {b: {image: 'nginx:1'}}\r\n"
		new := strings.Replace(old, "nginx:1", "nginx:2", 1)
		sum := fileHash(old)
		s := recoveryFiles{Inputs: map[string]*string{f: &sum, "/fileonly/.env": nil}, Changes: []savedFileChange{{Path: f, Before: &old, After: fileHash(new)}}, Token: strings.Repeat("d", 32), LockPath: projectLockPath(p.Dir, p.Project)}
		blocked := errors.New("fixture checkpoint denied")
		if e := restoreOwnedFile(t.Context(), fs, p, actual, s, func(context.Context) error { return blocked }); !errors.Is(e, blocked) {
			t.Fatal("checkpoint denial", e)
		}
		text, e := readInput(fs, f, false)
		if e != nil || *text != new {
			t.Fatal("changed before checkpoint")
		}
		// A normal external edit during queue checkpoint must not be overwritten by the staged copy.
		write := func(text string) {
			t.Helper()
			dest, e := fs.OpenFile(f, os.O_WRONLY|os.O_TRUNC)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = dest.Write([]byte(text)); e != nil {
				t.Fatal(e)
			}
			if e = dest.Close(); e != nil {
				t.Fatal(e)
			}
		}
		external := new + "# external edit\r\n"
		if e := restoreOwnedFile(t.Context(), fs, p, actual, s, func(context.Context) error { write(external); return nil }); e == nil {
			t.Fatal("external edit accepted")
		}
		text, e = readInput(fs, f, false)
		if e != nil || *text != external {
			t.Fatal("external edit lost")
		}
		write(new)
		calls := 0
		for range 2 {
			if e := restoreOwnedFile(t.Context(), fs, p, actual, s, func(context.Context) error { calls++; return nil }); e != nil {
				t.Fatal("restore", e)
			}
		}
		text, e = readInput(fs, f, false)
		if e != nil || *text != old || calls != 1 {
			t.Fatal("not restored exactly once")
		}
		st, e = fs.Stat(f)
		if e != nil || st.Mode().Perm() != 0640 {
			t.Fatal("mode changed")
		}
		// First enrollment wrote a separate override. Undo only that file; the primary Compose file must remain byte-identical.
		p.Strategy = "override"
		override := p.Dir + "/.releasetracker-fileonly.override.yml"
		s.Inputs[override] = nil
		s.Changes = []savedFileChange{{Path: override, After: fileHash("services: {b: {image: nginx:2}}\n")}}
		if e := restoreOwnedFile(t.Context(), fs, p, actual, s, func(context.Context) error { return nil }); e != nil {
			t.Fatal("remove first-enrollment override", e)
		}
		if _, e = fs.Lstat(override); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("override retained")
		}
		text, e = readInput(fs, f, false)
		if e != nil || *text != old {
			t.Fatal("override restore changed base file")
		}
		testForwardFiles(t, fs, c, p, actual, s.Token)
		ls, e := fs.ReadDir(s.LockPath)
		if e != nil || len(ls) != 1 || ls[0].Name() != "owner" {
			t.Fatal("lock or staging cleanup")
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
}
