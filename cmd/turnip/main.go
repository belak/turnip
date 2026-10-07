// Command turnip manages a FLAC master library and its derived MP3 tree.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/belak/turnip/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Main(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
