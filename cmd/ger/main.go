// Command ger is a fast, API-driven Gerrit Code Review CLI.
package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/aaronshaf/ger/internal/cli"
)

var exitFunc = os.Exit

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// Ignore SIGPIPE so broken stdout pipes (e.g. `ger cat ... | head`)
	// surface as syscall.EPIPE writes handled cleanly by cli.Execute rather
	// than killing the process with signal 13.
	signal.Ignore(syscall.SIGPIPE)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return cli.Execute(ctx, args, &cli.Env{
		Stdin:  stdin,
		Stdout: stdout,
		Stderr: stderr,
	})
}

func main() {
	exitFunc(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
