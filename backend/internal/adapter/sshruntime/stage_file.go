package sshruntime

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"github.com/pkg/sftp"
	"io"
	"os"
	"path"
	"unicode/utf8"
)

// Stage inside the private project lock: OpenFile cannot set an initial mode on SFTP v3. Never publish a partial file.
func stageFile(fs *sftp.Client, lock, token, body string, old os.FileInfo) (name string, err error) {
	if !lockToken.MatchString(token) || len(body) > 1<<20 || !utf8.ValidString(body) {
		return "", errRecoveryFiles
	}
	real, e := fs.RealPath(lock)
	if e != nil || real != lock {
		return "", errRecoveryFiles
	}
	st, e := fs.Lstat(lock)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return "", errRecoveryFiles
	}
	owner, e := readInput(fs, path.Join(lock, "owner"), false)
	if e != nil || owner == nil || *owner != token {
		return "", errRecoveryFiles
	}
	var attrs *sftp.FileStat
	if old != nil {
		var ok bool
		attrs, ok = old.Sys().(*sftp.FileStat)
		if !ok || !old.Mode().IsRegular() || old.Mode()&(os.ModeSticky|os.ModeSetuid|os.ModeSetgid) != 0 {
			return "", errRecoveryFiles
		}
	}
	var random [16]byte
	rand.Read(random[:])
	tmp := path.Join(lock, ".stage-"+hex.EncodeToString(random[:]))
	f, e := fs.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if e != nil {
		return "", errRecoveryFiles
	}
	defer func() {
		if e := f.Close(); e != nil {
			err = errors.Join(err, errRecoveryFiles)
		}
		if err != nil {
			name = ""
			if e := fs.Remove(tmp); e != nil && !errors.Is(e, os.ErrNotExist) {
				err = errors.Join(err, errors.New("ssh_staging_cleanup_unconfirmed"))
			}
		}
	}()
	if e = f.Chmod(0600); e != nil {
		return "", errRecoveryFiles
	}
	if n, e := io.WriteString(f, body); e != nil || n != len(body) {
		return "", errRecoveryFiles
	}
	if attrs != nil {
		st, e = f.Stat()
		if e != nil {
			return "", errRecoveryFiles
		}
		created, ok := st.Sys().(*sftp.FileStat)
		if !ok {
			return "", errRecoveryFiles
		}
		if created.UID != attrs.UID || created.GID != attrs.GID {
			if e = f.Chown(int(attrs.UID), int(attrs.GID)); e != nil {
				return "", errRecoveryFiles
			}
		}
		if e = f.Chmod(old.Mode().Perm()); e != nil {
			return "", errRecoveryFiles
		}
	}
	return tmp, nil
}
