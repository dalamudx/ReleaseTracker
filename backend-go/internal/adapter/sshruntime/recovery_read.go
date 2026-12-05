package sshruntime

import (
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"os"
	"path"
)

// inspectRecoveryFiles never opens a path taken from the snapshot. Only the pinned owner, configured files and derived lock directory determine remote reads.
func inspectRecoveryFiles(fs *sftp.Client, p ComposeProject, owner, want runtimeconn.SSHProjectOwner, saved recoveryFiles, action string) (fileDecision, error) {
	var zero fileDecision
	lock := projectLockPath(owner.Directory, p.Project)
	if owner != want || saved.LockPath != lock || !lockToken.MatchString(saved.Token) {
		return zero, errRecoveryFiles
	}
	st, e := fs.Lstat(lock)
	present := e == nil
	if !present && !errors.Is(e, os.ErrNotExist) {
		return zero, errRecoveryFiles
	}
	var token *string
	if present {
		if !st.IsDir() {
			return zero, errRecoveryFiles
		}
		real, e := fs.RealPath(lock)
		if e != nil || real != lock {
			return zero, errRecoveryFiles
		}
		token, e = readInput(fs, path.Join(lock, "owner"), false)
		if e != nil || token == nil || *token != saved.Token {
			return zero, errRecoveryFiles
		}
	} else if action != "verify_and_unlock" {
		return zero, errRecoveryFiles
	}
	live, e := readProjectInputs(p, owner, want, fs)
	if e != nil {
		return zero, e
	}
	return p.reviewRecoveryFiles(owner.Directory, action, saved, live, token, present)
}
