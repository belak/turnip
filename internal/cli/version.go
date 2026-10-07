package cli

import (
	"context"
	"fmt"

	"github.com/belak/x/versionx"
	"github.com/peterbourgon/ff/v4"
)

// Version is stamped at build time with -ldflags "-X ...cli.Version=...".
// When empty, the VCS revision from the build info is used.
var Version string

func (a *app) versionCommand(parent *ff.FlagSet) *ff.Command {
	return &ff.Command{
		Name:      "version",
		Usage:     "turnip version",
		ShortHelp: "print the turnip version",
		Flags:     ff.NewFlagSet("version").SetParent(parent),
		Exec: func(_ context.Context, args []string) error {
			if len(args) > 0 {
				return usageErr(fmt.Errorf("version takes no arguments"))
			}
			fmt.Fprintf(a.stdout, "turnip %s (%s)\n", versionx.Get(Version), versionx.GoVersion())
			return nil
		},
	}
}
