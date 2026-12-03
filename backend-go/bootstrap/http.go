// Package bootstrap owns construction and lifetime of the preview server.
package bootstrap

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/route"
)

// No worker, storage initializer, or outbound adapter is constructed here.
func Serve(ctx context.Context, listener net.Listener) error {
	s := &http.Server{Handler: route.New(controller.Health{}), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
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
