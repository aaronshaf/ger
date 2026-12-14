// Command ger is a fast, API-driven Gerrit Code Review CLI.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/aaronshaf/ger/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Execute(ctx, os.Args[1:], &cli.Env{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	})
	stop()
	os.Exit(code)
}
