package sshruntime

import (
	"context"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
	"github.com/pkg/sftp"
	"os"
	"path"
	"reflect"
	"strings"
)

func checkLockedInputs(fs *sftp.Client, p ComposeProject, owner runtimeconn.SSHProjectOwner, token string, inputs SourceInputs) error {
	dir, e := fs.RealPath(p.Dir)
	if e != nil || dir != owner.Directory {
		return errProject
	}
	lock := owner.LockPath()
	real, e := fs.RealPath(lock)
	if e != nil || real != lock {
		return errProjectLock
	}
	st, e := fs.Lstat(lock)
	if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return errProjectLock
	}
	held, e := readInput(fs, path.Join(lock, "owner"), false)
	if e != nil || held == nil || *held != token {
		return errProjectLock
	}
	live, e := readProjectInputs(p, owner, owner, fs)
	if e != nil || !reflect.DeepEqual(live.files, inputs.files) {
		return errImagePlan
	}
	return nil
}

// Install the reviewed file only. The caller owns the lock through subsequent service recreation and must retain it on an uncertain write.
func installReviewedFile(ctx context.Context, fs *sftp.Client, c *Connection, p ComposeProject, owner runtimeconn.SSHProjectOwner, token string, inputs SourceInputs, plan LiteralImagePlan, checkpoint func(context.Context) error) (err error) {
	if checkpoint == nil || owner.Project != p.Project || !lockToken.MatchString(token) {
		return errProjectLock
	}
	lock := owner.LockPath()
	check := func() error {
		return c.readOperation(ctx, func() error { return checkLockedInputs(fs, p, owner, token, inputs) })
	}
	if e := check(); e != nil {
		return e
	}
	before, ok := inputs.files[plan.file]
	if !ok {
		return errImagePlan
	}
	rel, ok := strings.CutPrefix(plan.file, strings.TrimSuffix(path.Clean(p.Dir), "/")+"/")
	if !ok || rel == "" || path.Clean(rel) != rel || path.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		return errImagePlan
	}
	dest := path.Join(owner.Directory, rel)
	actualArgs, e := p.withObservedEnv(inputs).ProjectArgs(inputs.files[p.overridePath()] != nil || p.Strategy == "override" && plan.file == p.overridePath())
	if e != nil {
		return e
	}
	cwd := "cd " + quoteArg(owner.Directory) + " && "
	validate := func(args []string) error {
		return c.readOperation(ctx, func() error {
			render, e := readComposeRender(c, cwd, args)
			if e != nil {
				return e
			}
			return plan.ValidateRendered(render)
		})
	}
	tmp := ""
	var old os.FileInfo
	defer func() {
		if tmp != "" {
			e := c.writeOperation(ctx, func() error { return fs.Remove(tmp) })
			if e != nil && !errors.Is(e, os.ErrNotExist) {
				err = errors.Join(err, errors.New("ssh_staging_cleanup_unconfirmed"))
			}
		}
	}()
	if before == nil || *before != plan.staged {
		e = c.writeOperation(ctx, func() error {
			if before != nil {
				var e error
				old, e = fs.Lstat(dest)
				if e != nil {
					return errImagePlan
				}
			} else if plan.file != p.overridePath() || p.Strategy != "override" {
				return errImagePlan
			}
			var e error
			tmp, e = stageFile(fs, lock, token, plan.staged, old)
			return e
		})
		if e != nil {
			return e
		}
		args, e := p.stagedArgs(inputs, plan, tmp, lock)
		if e != nil {
			return e
		}
		if e = validate(args); e != nil {
			return e
		}
	} else if e = validate(actualArgs); e != nil {
		return e
	}
	if e = check(); e != nil {
		return e
	}
	// The callback may pull images and commit a database checkpoint; each operation owns its deadline.
	if e = checkpoint(ctx); e != nil {
		return e
	}
	if e = check(); e != nil {
		return e
	}
	if tmp != "" {
		e = c.writeOperation(ctx, func() error {
			staged, e := readInput(fs, tmp, false)
			if e != nil || staged == nil || *staged != plan.staged {
				return errImagePlan
			}
			if old != nil {
				now, e := fs.Lstat(dest)
				if e != nil || now.Mode() != old.Mode() {
					return errImagePlan
				}
				a, ok := old.Sys().(*sftp.FileStat)
				b, ok2 := now.Sys().(*sftp.FileStat)
				if !ok || !ok2 || a.UID != b.UID || a.GID != b.GID {
					return errImagePlan
				}
				if e = fs.PosixRename(tmp, dest); e != nil {
					return errImagePlan
				}
			} else if e = fs.Rename(tmp, dest); e != nil {
				return errImagePlan
			}
			tmp = ""
			return nil
		})
		if e != nil {
			return e
		}
	}
	return validate(actualArgs)
}
