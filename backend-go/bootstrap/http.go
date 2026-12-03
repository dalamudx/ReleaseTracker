// Package bootstrap owns construction and lifetime of the preview server.
package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/route"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/tasklist"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
)

// The CLI always supplies the fixed release path; tests supply a private directory.
func Serve(ctx context.Context, listener net.Listener, dir string) error {
	h := controller.Health{}
	var access identity.Access
	var tasks tasklist.Reader
	if sqlite.LegacyPathConflicts(dir, os.Getenv("RELEASETRACKER_DB_PATH")) {
		slog.Warn("preview preflight failed", "reason", "legacy_path_conflict")
	} else if preview, err := sqlite.OpenPreview(ctx, dir); err != nil {
		slog.Warn("preview preflight failed", "reason", err.Error())
	} else {
		defer preview.Close()
		h.Check = preview.Ready
		tasks = preview
		access = identity.Access{Reader: preview, Key: preview.JWTVerificationKey()}
	}
	s := &http.Server{Handler: route.New(h, access, tasks), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	done := make(chan error, 1)
	go func() { done <- s.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := s.Shutdown(shutdown)
		if err != nil {
			_ = s.Close()
		}
		if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
			return errors.Join(err, serveErr)
		}
		return err
	}
}
