package sshruntime

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"os"
	"path"
	"strings"
)

// Restore only the reviewed file, retaining its lock. The caller must supply a durable last-moment write checkpoint; this adapter alone does not authorize a task.
func restoreOwnedFile(ctx context.Context, fs *sftp.Client, p ComposeProject, owner runtimeconn.SSHProjectOwner, snap recoveryFiles, checkpoint func(context.Context) error) (err error) {
	if checkpoint == nil {
		return errRecoveryFiles
	}
	review := func() (fileDecision, error) { return inspectRecoveryFiles(fs, p, owner, owner, snap, "restore_files") }
	d, e := review()
	if e != nil || d.change == nil {
		return e
	}
	ch := d.change
	logical := strings.TrimSuffix(path.Clean(p.Dir), "/") + "/"
	rel, ok := strings.CutPrefix(ch.Path, logical)
	if !ok || rel == "" || path.Clean(rel) != rel || strings.HasPrefix(rel, "../") || path.IsAbs(rel) {
		return errRecoveryFiles
	}
	dest := path.Join(owner.Directory, rel)
	old, e := fs.Lstat(dest)
	if e != nil || !old.Mode().IsRegular() || old.Mode()&(os.ModeSticky|os.ModeSetuid|os.ModeSetgid) != 0 {
		return errRecoveryFiles
	}
	original, ok := old.Sys().(*sftp.FileStat)
	if !ok {
		return errRecoveryFiles
	}
	var tmp string
	if ch.Before != nil {
		tmp, e = stageFile(fs, snap.LockPath, snap.Token, *ch.Before, old)
		if e != nil {
			return e
		}
		defer func() {
			if tmp != "" {
				if e := fs.Remove(tmp); e != nil && !errors.Is(e, os.ErrNotExist) {
					err = errors.Join(err, errors.New("ssh_restore_staging_cleanup_unconfirmed"))
				}
			}
		}()
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if e = checkpoint(ctx); e != nil {
		return e
	}
	d, e = review()
	if e != nil || d.change == nil {
		return e
	}
	again, e := fs.Lstat(dest)
	if e != nil || again.Mode() != old.Mode() {
		return errRecoveryFiles
	}
	attr, ok := again.Sys().(*sftp.FileStat)
	if !ok || attr.UID != original.UID || attr.GID != original.GID {
		return errRecoveryFiles
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if tmp == "" {
		e = fs.Remove(dest)
	} else {
		e = fs.PosixRename(tmp, dest)
		if e == nil {
			tmp = ""
		}
	}
	if e != nil {
		return errRecoveryFiles
	}
	done, e := review()
	if e != nil || done.change != nil {
		return errRecoveryFiles
	}
	if ch.Before == nil {
		_, e = fs.Lstat(dest)
		if !errors.Is(e, os.ErrNotExist) {
			return errRecoveryFiles
		}
	}
	return nil
}
