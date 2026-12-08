// Command relay-media-audio is the audio pipeline worker (P1-06). Each subcommand is one workflow step:
// it reads from and writes to S3 by key and emits a JSON result. See docs/audio.md.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/gracefulinfra/relay-media-workers/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	code := cli.Run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
