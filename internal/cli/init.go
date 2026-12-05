package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/marker"
)

func (a *app) initCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("init").SetParent(parent)
	var root string
	flags.StringVar(&root, 0, "root", "", "the library `root` (default paths.root)")
	return &ff.Command{
		Name:      "init",
		Usage:     "turnip init [--root R]",
		ShortHelp: "mark a directory as the library root",
		LongHelp: "Writes .turnip-library in the library root, which import, rename,\n" +
			"fix, and mirror need before they use it. An unmounted share leaves\n" +
			"an empty directory that looks like a new library; without the\n" +
			"marker, turnip refuses to write into it. Run it once per library.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return usageErr(errors.New("init takes no arguments; pass --root or set paths.root"))
			}
			return a.init(root)
		},
	}
}

func (a *app) init(flag string) error {
	cfg, _, err := a.loadConfig()
	if err != nil {
		return err
	}
	root, err := rootDir(flag, cfg.Paths.Root)
	if err != nil {
		return err
	}
	wrote, err := marker.Write(root, marker.Library, marker.LibraryContent)
	if err != nil {
		return failureErr(err)
	}
	if !wrote {
		fmt.Fprintf(a.stdout, "%s: already marked as the library\n", root)
		return nil
	}
	fmt.Fprintf(a.stdout, "%s: marked as the library\n", root)
	return nil
}
