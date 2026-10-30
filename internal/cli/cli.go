// Package cli implements the turnip command line.
package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v4"
	"github.com/peterbourgon/ff/v4/ffhelp"
	"golang.org/x/sys/unix"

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
	ctx        context.Context
	stdin      *bufio.Reader
	lines      chan lineResult
	wants      chan struct{}
	reading    bool
	eof        bool
	stdout     io.Writer
	stderr     io.Writer
	tty        bool
	color      bool
	configPath string
	dbPath     string
	// editorIn and editorOut are the terminal $EDITOR runs on.
	editorIn  io.Reader
	editorOut io.Writer
	// mbService overrides the MusicBrainz service, for tests.
	mbService *MusicBrainz
}

// IO is a command's standard streams. TTY says whether stdin and stderr
// are terminals, which allows prompting; every writing command needs one.
// Color says whether stdout takes ANSI colors.
type IO struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	TTY    bool
	Color  bool
	// EditorIn and EditorOut are the terminal streams $EDITOR runs on;
	// nil gives it none.
	EditorIn  io.Reader
	EditorOut io.Writer
	// MusicBrainz, when set, replaces the public MusicBrainz service.
	MusicBrainz *MusicBrainz
}

// MusicBrainz is a MusicBrainz web service, the Cover Art Archive, and the
// spacing between MusicBrainz requests. Tests point Turnip at a local
// server.
type MusicBrainz struct {
	URL         string
	CoverArtURL string
	Interval    time.Duration
}

// Main runs turnip with args (without the program name) on the process's
// standard streams and returns the exit code.
func Main(ctx context.Context, args []string) int {
	// The editor gets the terminal: stdout when it is one, else stderr.
	editorOut := os.Stderr
	if isTerminal(os.Stdout) {
		editorOut = os.Stdout
	}
	return Run(ctx, args, IO{
		Stdin:     os.Stdin,
		Stdout:    os.Stdout,
		Stderr:    os.Stderr,
		TTY:       isTerminal(os.Stdin) && isTerminal(os.Stderr),
		Color:     isTerminal(os.Stdout) && os.Getenv("NO_COLOR") == "",
		EditorIn:  os.Stdin,
		EditorOut: editorOut,
	})
}

// isTerminal reports whether f is a terminal, not merely a character
// device such as /dev/null.
func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), getTermios)
	return err == nil
}

// Run runs turnip with args (without the program name) and returns the
// exit code.
func Run(ctx context.Context, args []string, stdio IO) int {
	stdin := stdio.Stdin
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	stdout, stderr := stdio.Stdout, stdio.Stderr
	a := &app{
		ctx: ctx, stdin: bufio.NewReader(stdin), stdout: stdout, stderr: stderr, tty: stdio.TTY, color: stdio.Color,
		editorIn: stdio.EditorIn, editorOut: stdio.EditorOut, mbService: stdio.MusicBrainz,
	}

	rootFlags := ff.NewFlagSet("turnip")
	rootFlags.StringVar(&a.configPath, 0, "config", "", "config file (default $TURNIP_CONFIG, then $XDG_CONFIG_HOME/turnip/config.toml)")
	rootFlags.StringVar(&a.dbPath, 0, "db", "", "library database (default $TURNIP_DB, then $XDG_DATA_HOME/turnip/turnip.db)")

	root := &ff.Command{
		Name:      "turnip",
		Usage:     "turnip [FLAGS] <SUBCOMMAND> ...",
		ShortHelp: "manage a FLAC master library and its mirrors",
		Flags:     rootFlags,
		Subcommands: []*ff.Command{
			a.importCommand(rootFlags),
			a.editCommand(rootFlags),
			a.fixCommand(rootFlags),
			a.mirrorCommand(rootFlags),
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

func (a *app) resolveDBPath() (string, error) {
	if a.dbPath != "" {
		return a.dbPath, nil
	}
	if env := os.Getenv("TURNIP_DB"); env != "" {
		return env, nil
	}
	return config.DefaultDatabasePath()
}

func (a *app) warn(format string, args ...any) {
	fmt.Fprintf(a.stderr, "turnip: "+format+"\n", args...)
}
