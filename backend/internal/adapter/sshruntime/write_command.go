package sshruntime

import (
	"context"
	"errors"
	"strings"
	"time"
)

var errWriteCommand = errors.New("ssh_write_failed_check_remote_host")

// Never retry a mutation: a lost SSH reply does not prove that the remote operation did not run.
func (c *Connection) writeOperation(ctx context.Context, run func() error) error {
	return c.operation(ctx, c.writeTimeout, run)
}
func (c *Connection) readOperation(ctx context.Context, run func() error) error {
	return c.operation(ctx, c.readTimeout, run)
}
func (c *Connection) operation(ctx context.Context, timeout time.Duration, run func() error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if e := ctx.Err(); e != nil {
		return e
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	e := run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return e
}

func (c *Connection) writeCommand(ctx context.Context, directory string, args []string) error {
	if len(args) == 0 || directory == "" {
		return errWriteCommand
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = quoteArg(a)
	}
	return c.writeOperation(ctx, func() error {
		s, e := c.target.NewSession()
		if e != nil {
			return errWriteCommand
		}
		defer s.Close()
		// Discard both streams: Compose diagnostics may contain private interpolation values.
		if e = s.Run("cd " + quoteArg(directory) + " && " + strings.Join(quoted, " ")); e != nil {
			return errWriteCommand
		}
		return nil
	})
}
