// Command turnip tags, names, and tidies FLAC albums, one album directory
// at a time.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/belak/turnip/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Main(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}
