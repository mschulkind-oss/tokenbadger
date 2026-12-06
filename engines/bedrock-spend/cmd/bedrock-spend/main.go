package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/mschulkind-oss/bedrock-spend/internal/cli"
)

func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
}

func main() { os.Exit(run()) }
