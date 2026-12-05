// Package cli implements the turnip command line: flags, config loading,
// the prompts, and exit codes. It wires the adapters to the stages.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/belak/x/versionx"
	"github.com/peterbourgon/ff/v4"
	"github.com/peterbourgon/ff/v4/ffhelp"
	"golang.org/x/term"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/retag"
)

// Exit codes.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
	// exitPending is -n finding changes it would apply.
	exitPending = 3
)

// exitError carries an exit code with its error. A quiet one is not
// printed: the screen or a prompt already said it.
type exitError struct {
	code  int
	err   error
	quiet bool
}

func (e *exitError) Error() string { return e.err.Error() }

func (e *exitError) Unwrap() error { return e.err }

func usageErr(err error) error   { return &exitError{code: exitUsage, err: err} }
func failureErr(err error) error { return &exitError{code: exitFailure, err: err} }

func quietExit(code int, msg string) *exitError {
	return &exitError{code: code, err: errors.New(msg), quiet: true}
}

var (
	// errPending ends a -n run that found changes.
	errPending = quietExit(exitPending, "changes pending")
	// errShown ends a run whose errors are already on the screen.
	errShown = quietExit(exitFailure, "not applied")
	// errQuit ends a run the user quit at the change screen, and
	// errSkipped one whose album they skipped at the release prompt.
	// Nothing was written, and nothing after the review may run.
	errQuit    = quietExit(exitOK, "quit")
	errSkipped = quietExit(exitOK, "skipped")
)

// app holds what every command shares.
type app struct {
	stdin  *lineReader
	stdout io.Writer
	stderr io.Writer
	tty    bool
	color  bool
	// width is stderr's terminal width, 0 when unknown.
	width      int
	verbose    bool
	configPath string
	// editorIn and editorOut are the terminal $EDITOR runs on.
	editorIn  io.Reader
	editorOut io.Writer
	// mbService overrides the MusicBrainz service, for tests.
	mbService *MusicBrainz
}

// IO is a command's standard streams. TTY says whether stdin and stderr
// are terminals, which allows prompting; Color whether stdout takes ANSI
// colors.
type IO struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	TTY    bool
	Color  bool
	// Width is stderr's terminal width, which progress lines are cut to;
	// 0 when unknown.
	Width int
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
		Width:     termWidth(os.Stderr),
		EditorIn:  os.Stdin,
		EditorOut: editorOut,
	})
}

// termWidth is f's terminal width, or 0 when f is not a terminal.
func termWidth(f *os.File) int {
	w, _, err := term.GetSize(int(f.Fd()))
	if err != nil {
		return 0
	}
	return w
}

func isTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

// Run runs turnip with args (without the program name) and returns the
// exit code.
func Run(ctx context.Context, args []string, stdio IO) int {
	stdin := stdio.Stdin
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	stdout, stderr := stdio.Stdout, stdio.Stderr
	a := &app{
		stdin: newLineReader(stdin), stdout: stdout, stderr: stderr, tty: stdio.TTY, color: stdio.Color, width: stdio.Width,
		editorIn: stdio.EditorIn, editorOut: stdio.EditorOut, mbService: stdio.MusicBrainz,
	}
	root := a.rootCommand()

	err := root.Parse(args, ff.WithEnvVarPrefix("TURNIP"))
	switch {
	case errors.Is(err, ff.ErrHelp):
		fmt.Fprint(stdout, help(root.GetSelected()))
		return exitOK
	case err != nil:
		fmt.Fprintf(stderr, "turnip: %v\n", err)
		fmt.Fprint(stderr, help(root.GetSelected()))
		return exitUsage
	}

	err = root.Run(ctx)
	if errors.Is(err, ff.ErrNoExec) {
		fmt.Fprint(stderr, help(root.GetSelected()))
		return exitUsage
	}
	return report(stderr, err)
}

// rootCommand is the turnip command, with every subcommand.
func (a *app) rootCommand() *ff.Command {
	rootFlags := ff.NewFlagSet("turnip")
	rootFlags.StringVar(&a.configPath, 0, "config", "", "config file (default $XDG_CONFIG_HOME/turnip/config.toml)")
	rootFlags.BoolVar(&a.verbose, 'v', "verbose", "print every file as it is copied or written, as a log")

	return &ff.Command{
		Name:      "turnip",
		Usage:     "turnip [FLAGS] COMMAND [ARGS]",
		ShortHelp: "tag, name, and tidy a FLAC library",
		Flags:     rootFlags,
		Subcommands: []*ff.Command{
			a.initCommand(rootFlags),
			a.tagCommand(rootFlags),
			a.renameCommand(rootFlags),
			a.gainCommand(rootFlags),
			a.artCommand(rootFlags),
			a.compressCommand(rootFlags),
			a.fixCommand(rootFlags),
			a.importCommand(rootFlags),
			a.mirrorCommand(rootFlags),
			a.inspectCommand(rootFlags),
			a.doctorCommand(rootFlags),
			a.versionCommand(rootFlags),
		},
	}
}

// commandGroups sorts the root help's subcommands, most used first. A
// brief group lists only the names.
var commandGroups = []struct {
	title string
	names []string
	brief bool
}{
	{"EVERYDAY", []string{"import", "fix", "mirror"}, false},
	{"BUILDING BLOCKS", []string{"tag", "art", "gain", "compress", "rename"}, true},
	{"SETUP AND DEBUGGING", []string{"init", "doctor", "inspect", "version"}, false},
}

// help is a command's help, with the root's subcommands in commandGroups
// in place of one list, aligned across the groups.
func help(cmd *ff.Command) ffhelp.Help {
	h := ffhelp.Command(cmd)
	// ff takes a flag's placeholder from `backticks` in its usage, and
	// leaves them in.
	for i := range h {
		for j, line := range h[i].Lines {
			h[i].Lines[j] = strings.ReplaceAll(line, "`", "")
		}
	}
	if cmd.GetParent() != nil {
		return h
	}
	width := 0
	for _, c := range cmd.Subcommands {
		width = max(width, len(c.Name))
	}
	var out ffhelp.Help
	for _, s := range h {
		if s.Title != "SUBCOMMANDS" {
			out = append(out, s)
			continue
		}
		for _, g := range commandGroups {
			sec := ffhelp.NewSection(g.title)
			if g.brief {
				sec.Lines = []string{strings.Join(g.names, "   ")}
				out = append(out, sec)
				continue
			}
			for _, name := range g.names {
				for _, c := range cmd.Subcommands {
					if c.Name == name {
						sec.Lines = append(sec.Lines, fmt.Sprintf("%-*s   %s", width, c.Name, c.ShortHelp))
					}
				}
			}
			out = append(out, sec)
		}
	}
	return append(out, ffhelp.NewUntitledSection("Run 'turnip COMMAND --help' for more about a command."))
}

// report prints a command's error on stderr, unless it is quiet, and
// returns its exit code.
func report(stderr io.Writer, err error) int {
	if err == nil {
		return exitOK
	}
	ee, ok := errors.AsType[*exitError](err)
	if !ok || !ee.quiet {
		fmt.Fprintf(stderr, "turnip: %v\n", err)
	}
	if ok {
		return ee.code
	}
	return exitFailure
}

// loadConfig loads the config: --config, else $TURNIP_CONFIG (through the
// flag's environment variable), else the default path, which may be
// missing. Failures are usage errors.
func (a *app) loadConfig() (*config.Config, string, error) {
	path, optional := a.configPath, false
	if path == "" {
		p, err := config.DefaultPath()
		if err != nil {
			return nil, "", usageErr(err)
		}
		path, optional = p, true
	}
	cfg, err := config.Load(path, optional)
	if err != nil {
		return nil, path, usageErr(err)
	}
	return cfg, path, nil
}

// musicBrainz returns a client with requests spaced at the rate limit.
func (a *app) musicBrainz(cfg *config.Config) *mb.Client {
	c := &mb.Client{
		BaseURL:     mb.DefaultURL,
		CoverArtURL: mb.DefaultCoverArtURL,
		UserAgent:   "turnip/" + versionx.Get(Version) + " ( " + cfg.MB.Contact + " )",
		Limiter:     mb.NewLimiter(mb.Interval),
	}
	if s := a.mbService; s != nil {
		c.BaseURL, c.CoverArtURL = s.URL, s.CoverArtURL
		c.Limiter = mb.NewLimiter(s.Interval)
	}
	return c
}

// writer returns a writer for the album's files that reports to p.
func (a *app) writer(s *session, p *progress) *retag.Writer {
	return &retag.Writer{FLAC: s.flac, Progress: p}
}

func (a *app) warn(format string, args ...any) {
	fmt.Fprintf(a.stderr, "turnip: "+format+"\n", args...)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
