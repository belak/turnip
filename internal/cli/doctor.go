package cli

import (
	"context"
	"errors"
	"fmt"
	"text/tabwriter"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/doctor"
	"github.com/belak/turnip/internal/lock"
)

func (a *app) doctorCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("doctor").SetParent(parent)
	return &ff.Command{
		Name:      "doctor",
		Usage:     "turnip doctor",
		ShortHelp: "check helpers, roots, mounts, the lock, and the database",
		LongHelp: "Checks that flac, lame, and rsgain are on PATH and reports their\n" +
			"versions; that every configured root exists and no two overlap; NFS\n" +
			"attribute-cache options; who holds the writer lock; and the\n" +
			"database's integrity and schema. Failed root checks are reported\n" +
			"rather than refusing to run.",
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
	cfg, cfgPath, err := a.loadConfig(false)
	if err != nil {
		return err
	}

	checks := []doctor.Check{{Kind: "config", Name: cfgPath, Detail: "valid"}}
	checks = append(checks, doctor.Roots(cfg.Roots())...)
	for _, r := range cfg.Roots() {
		if c, ok := doctor.NFS(r); ok {
			checks = append(checks, c)
		}
	}
	for _, name := range doctor.Helpers {
		checks = append(checks, doctor.Helper(ctx, name))
	}
	dbPath, err := a.resolveDBPath()
	if err != nil {
		checks = append(checks, doctor.Check{Kind: "database", Status: doctor.Fail, Detail: err.Error()})
	} else {
		checks = append(checks, doctor.Database(ctx, dbPath), doctor.Schema(ctx, dbPath), doctor.Lock(lock.Path(dbPath)))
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
		fmt.Fprintf(a.stderr, "turnip: %d checks failed\n", failed)
		return failureErr(errPartial)
	}
	return nil
}
