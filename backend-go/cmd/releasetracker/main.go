package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/dalamudx/ReleaseTracker/backend-go/bootstrap"
	rtpl "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/templates"
	"github.com/gin-gonic/gin"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "render-template" {
		os.Exit(rtpl.RunSubcommand(os.Stdin, os.Stdout))
	}
	gin.SetMode(gin.ReleaseMode)
	if len(os.Args) != 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: releasetracker serve|render-template")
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
