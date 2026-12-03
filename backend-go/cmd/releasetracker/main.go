package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/dalamudx/ReleaseTracker/backend-go/bootstrap"
	"github.com/gin-gonic/gin"
)

func main() {
	gin.SetMode(gin.ReleaseMode)
	if len(os.Args) != 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: releasetracker serve")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", "127.0.0.1:18080")
	if err == nil {
		err = bootstrap.Serve(ctx, listener, "/app/backend/data")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "preview server failed")
		os.Exit(1)
	}
}
