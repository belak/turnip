// Command turnip manages a FLAC master library and its derived MP3 tree.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/peterbourgon/ff/v4"
	"github.com/peterbourgon/ff/v4/ffhelp"
)

func main() {
	root := &ff.Command{
		Name:      "turnip",
		Usage:     "turnip <SUBCOMMAND> ...",
		ShortHelp: "manage a FLAC master library and its MP3 tree",
		Flags:     ff.NewFlagSet("turnip"),
	}

	err := root.ParseAndRun(context.Background(), os.Args[1:])
	if errors.Is(err, ff.ErrHelp) || errors.Is(err, ff.ErrNoExec) {
		fmt.Fprint(os.Stderr, ffhelp.Command(root))
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "turnip: %v\n", err)
		os.Exit(1)
	}
}
