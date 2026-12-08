package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/dalamudx/ReleaseTracker/backend-go/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(cli.Run(ctx, os.Args[1:], cli.DefaultConfig()))
}
