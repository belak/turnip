// Package cli implements the turnip command line.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/peterbourgon/ff/v4"
	"github.com/peterbourgon/ff/v4/ffhelp"

	"github.com/belak/turnip/internal/config"
)

// Exit codes.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

// exitError carries an exit code with its error.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }

func (e *exitError) Unwrap() error { return e.err }

func usageErr(err error) error   { return &exitError{code: exitUsage, err: err} }
func failureErr(err error) error { return &exitError{code: exitFailure, err: err} }

// errPartial reports that a command finished but something was skipped or
// failed; the details are already on stderr.
var errPartial = errors.New("completed with errors")

// app holds what every command shares.
type app struct {
	stdout     io.Writer
	stderr     io.Writer
	configPath string
}

// Main runs turnip with args (without the program name) and returns the
// exit code.
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	a := &app{stdout: stdout, stderr: stderr}

	rootFlags := ff.NewFlagSet("turnip")
	rootFlags.StringVar(&a.configPath, 0, "config", "", "config file (default $TURNIP_CONFIG, then $XDG_CONFIG_HOME/turnip/config.toml)")

	root := &ff.Command{
		Name:      "turnip",
		Usage:     "turnip [FLAGS] <SUBCOMMAND> ...",
		ShortHelp: "manage a FLAC master library and its MP3 tree",
		Flags:     rootFlags,
		Subcommands: []*ff.Command{
			a.showCommand(rootFlags),
			a.doctorCommand(rootFlags),
			a.versionCommand(rootFlags),
		},
	}

	err := root.Parse(args)
	switch {
	case errors.Is(err, ff.ErrHelp):
		fmt.Fprint(stdout, ffhelp.Command(root.GetSelected()))
		return exitOK
	case err != nil:
		fmt.Fprintf(stderr, "turnip: %v\n", err)
		fmt.Fprint(stderr, ffhelp.Command(root.GetSelected()))
		return exitUsage
	}

	err = root.Run(ctx)
	if errors.Is(err, ff.ErrNoExec) {
		fmt.Fprint(stderr, ffhelp.Command(root.GetSelected()))
		return exitUsage
	}
	if err == nil {
		return exitOK
	}

	if !errors.Is(err, errPartial) {
		fmt.Fprintf(stderr, "turnip: %v\n", err)
	}
	if ee, ok := errors.AsType[*exitError](err); ok {
		return ee.code
	}
	return exitFailure
}

// loadConfig loads the config and checks gate 1: syntax, schema, and
// rules, plus the roots unless checkRoots is false. Failures are usage
// errors (exit 2).
func (a *app) loadConfig(checkRoots bool) (*config.Config, string, error) {
	path, err := a.resolveConfigPath()
	if err != nil {
		return nil, "", usageErr(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		return nil, path, usageErr(err)
	}
	if checkRoots {
		var errs []error
		for _, e := range config.CheckRoots(cfg.Roots()) {
			errs = append(errs, e)
		}
		if err := errors.Join(errs...); err != nil {
			return nil, path, usageErr(fmt.Errorf("%s: %w", path, err))
		}
	}
	return cfg, path, nil
}

func (a *app) resolveConfigPath() (string, error) {
	if a.configPath != "" {
		return a.configPath, nil
	}
	if env := os.Getenv("TURNIP_CONFIG"); env != "" {
		return env, nil
	}
	return config.DefaultPath()
}
