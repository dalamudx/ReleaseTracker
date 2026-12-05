package sshruntime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/pkg/sftp"
	"io"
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
		lock, e := fs.Lstat(snap.LockPath)
		if e != nil || !lock.IsDir() || lock.Mode().Perm()&0077 != 0 {
			return errRecoveryFiles
		}
		var token [16]byte
		if _, e = rand.Read(token[:]); e != nil {
			return e
		}
		tmp = path.Join(snap.LockPath, ".restore-"+hex.EncodeToString(token[:]))
		f, e := fs.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if e != nil {
			return errRecoveryFiles
		}
		defer func() {
			if tmp != "" {
				if e := fs.Remove(tmp); e != nil && !errors.Is(e, os.ErrNotExist) {
					err = errors.Join(err, errors.New("ssh_restore_staging_cleanup_unconfirmed"))
				}
			}
		}()
		defer f.Close()
		if e = f.Chmod(0600); e != nil {
			return errRecoveryFiles
		}
		n, e := io.WriteString(f, *ch.Before)
		if e != nil || n != len(*ch.Before) {
			return errRecoveryFiles
		}
		st, e := f.Stat()
		if e != nil {
			return errRecoveryFiles
		}
		created, ok := st.Sys().(*sftp.FileStat)
		if !ok {
			return errRecoveryFiles
		}
		if created.UID != original.UID || created.GID != original.GID {
			if e = f.Chown(int(original.UID), int(original.GID)); e != nil {
				return errRecoveryFiles
			}
		}
		if e = f.Chmod(old.Mode().Perm()); e != nil {
			return errRecoveryFiles
		}
		if e = f.Close(); e != nil {
			return errRecoveryFiles
		}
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
