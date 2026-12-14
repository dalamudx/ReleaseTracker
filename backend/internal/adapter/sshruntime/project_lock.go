package sshruntime

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
	"github.com/pkg/sftp"
	"io"
	"os"
	"path"
)

var errProjectLock = errors.New("ssh_project_busy_or_requires_reconciliation")

func acquireProjectLock(c *Connection, fs *sftp.Client, owner runtimeconn.SSHProjectOwner) (string, error) {
	return acquireProjectLockWithToken(c, fs, owner, newLockToken())
}

func newLockToken() string {
	var random [16]byte
	rand.Read(random[:])
	return hex.EncodeToString(random[:])
}

func acquireProjectLockWithToken(c *Connection, fs *sftp.Client, owner runtimeconn.SSHProjectOwner, token string) (string, error) {
	if !lockToken.MatchString(token) || !projectName.MatchString(owner.Project) || !path.IsAbs(owner.Directory) || path.Clean(owner.Directory) != owner.Directory {
		return "", errProjectLock
	}
	dir, e := fs.RealPath(owner.Directory)
	if e != nil || dir != owner.Directory {
		return "", errProjectLock
	}
	lock := projectLockPath(dir, owner.Project)
	// Mkdir in SFTP v3 cannot supply the initial mode through this client. Never create a temporarily shared lock directory.
	res, e := c.probeCommand("mkdir -m 700 -- " + quoteArg(lock))
	if e != nil || !res.ok {
		return "", errProjectLock
	}
	real, e := fs.RealPath(lock)
	if e != nil || real != lock {
		return "", errProjectLock
	}
	st, e := fs.Lstat(lock)
	if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return "", errProjectLock
	}
	f, e := fs.OpenFile(path.Join(lock, "owner"), os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if e != nil {
		return "", errProjectLock
	}
	e = f.Chmod(0600)
	if e == nil {
		var n int
		n, e = io.WriteString(f, token)
		if n != len(token) {
			e = io.ErrShortWrite
		}
	}
	closeErr := f.Close()
	if e != nil || closeErr != nil {
		return "", errProjectLock
	}
	return token, nil
}

// A lost acknowledgement leaves an uncertain lock. Never remove a replacement owner or clean unknown contents.
func releaseProjectLock(fs *sftp.Client, lock, token string) error {
	if !lockToken.MatchString(token) {
		return errProjectLock
	}
	real, e := fs.RealPath(lock)
	if e != nil || real != lock {
		return errProjectLock
	}
	entries, e := fs.ReadDir(lock)
	if e != nil || len(entries) != 1 || entries[0].Name() != "owner" {
		return errProjectLock
	}
	name := path.Join(lock, "owner")
	s, e := readInput(fs, name, false)
	if e != nil || s == nil || *s != token {
		return errProjectLock
	}
	if e = fs.Remove(name); e != nil {
		return errProjectLock
	}
	if e = fs.RemoveDirectory(lock); e != nil {
		return errProjectLock
	}
	return nil
}
