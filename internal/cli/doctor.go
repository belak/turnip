package cli

import (
	"context"
	"errors"
	"fmt"
	"text/tabwriter"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/doctor"
)

func (a *app) doctorCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("doctor").SetParent(parent)
	return &ff.Command{
		Name:      "doctor",
		Usage:     "turnip doctor",
		ShortHelp: "check the config and the helpers turnip runs",
		LongHelp: "Checks that the config loads, and that flac, rsgain, and lame\n" +
			"(as [helpers] names them) run, and reports their versions.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return usageErr(errors.New("doctor takes no arguments"))
			}
			return a.doctor(ctx)
		},
	}
}

func (a *app) doctor(ctx context.Context) error {
	cfg, path, err := a.loadConfig()
	if err != nil {
		return err
	}
	checks := []doctor.Check{
		{Kind: "config", Name: path, Detail: "valid"},
		doctor.Helper(ctx, "flac", cfg.Helpers.FLAC),
		doctor.Helper(ctx, "rsgain", cfg.Helpers.RSGain),
		doctor.Helper(ctx, "lame", cfg.Helpers.LAME),
	}
	w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	failed := 0
	for _, c := range checks {
		if c.Status == doctor.Fail {
			failed++
		}
		fmt.Fprintf(w, "%-4s\t%s\t%s\t%s\n", c.Status, c.Kind, c.Name, c.Detail)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if failed > 0 {
		return failureErr(fmt.Errorf("%s failed", plural(failed, "check", "checks")))
	}
	return nil
}
