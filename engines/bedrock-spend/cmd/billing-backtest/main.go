package main

import (
	"context"
	"github.com/mschulkind-oss/bedrock-spend/internal/backtest"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(backtest.Run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
