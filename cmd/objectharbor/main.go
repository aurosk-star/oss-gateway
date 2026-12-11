package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"oneimg/internal/ai/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	home, _ := os.UserHomeDir()
	code := cli.Run(ctx, os.Args[1:], os.Environ(), home, os.Stdin, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
