package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/lame"
	"github.com/belak/turnip/internal/marker"
	"github.com/belak/turnip/internal/mirror"
)

type mirrorOpts struct {
	root, name                        string
	jobs                              int
	dryRun, yes, reencode, full, init bool
}

func (a *app) mirrorCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("mirror").SetParent(parent)
	var o mirrorOpts
	flags.StringVar(&o.name, 0, "mirror", config.DefaultMirror, "sync the mirror called `NAME`")
	flags.StringVar(&o.root, 0, "root", "", "the library `root` (default paths.root)")
	flags.BoolVar(&o.dryRun, 'n', "dry-run", "show the change screen and stop; exit 3 when there are changes")
	flags.BoolVar(&o.yes, 'y', "yes", "apply without asking, on a terminal or not")
	flags.BoolVar(&o.reencode, 0, "reencode", "encode every file again, whatever settings it was encoded with")
	flags.IntVar(&o.jobs, 0, "jobs", 0, "encode `N` files at once (default one per CPU)")
	flags.BoolVar(&o.full, 0, "full", "read every album, even those unchanged since the last sync")
	flags.BoolVar(&o.init, 0, "init", "only mark the mirror's root as this mirror's, for its first sync")
	return &ff.Command{
		Name:      "mirror",
		Usage:     "turnip mirror [--mirror NAME] [--init | -n | -y] [--full] [--reencode] [--jobs N]",
		ShortHelp: "keep an MP3 copy of the library in sync",
		LongHelp: "Syncs a mirror: an MP3 for each FLAC in the library, at the same path\n" +
			"under the mirror's root, with the same tags, ReplayGain, and cover.\n" +
			"Only new audio, or audio with new lame settings, is encoded; a tag\n" +
			"change is a retag and a moved album a move. Albums gone from the\n" +
			"library are removed from the mirror, and files the mirror did not\n" +
			"write are left alone.\n" +
			"\n" +
			"Mirrors are the config's [mirrors.NAME] tables; --mirror picks one.\n" +
			"Before the first sync, --init marks the mirror's root, so an\n" +
			"unmounted share is an error rather than an empty new mirror. Albums\n" +
			"unchanged since the last sync are not read again; --full reads them\n" +
			"all.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return usageErr(errors.New("mirror takes no arguments; it syncs the whole library"))
			}
			return a.mirror(ctx, o)
		},
	}
}

func (a *app) mirror(ctx context.Context, o mirrorOpts) error {
	if o.init && (o.dryRun || o.yes || o.reencode || o.full) {
		return usageErr(errors.New("--init only marks the mirror's root; sync with another run"))
	}
	cfg, _, err := a.loadConfig()
	if err != nil {
		return err
	}
	m, err := cfg.Mirror(o.name)
	if err != nil {
		return usageErr(err)
	}
	if info, err := os.Stat(m.Root); err != nil || !info.IsDir() {
		return failureErr(fmt.Errorf("mirror %s: %s is not a directory; is it mounted?", o.name, m.Root))
	}
	root, err := rootDir(m.Root, "")
	if err != nil {
		return failureErr(fmt.Errorf("mirror %s: %w", o.name, err))
	}
	if o.init {
		return a.initMirror(o, root, cfg.Paths.Root)
	}
	if err := marker.Check(root, marker.Mirror, o.name); err != nil {
		if errors.Is(err, marker.ErrMissing) {
			return failureErr(fmt.Errorf("mirror %s: no %s in %s; is it mounted? (turnip mirror --init marks a new mirror)", o.name, marker.Mirror, root))
		}
		return failureErr(fmt.Errorf("mirror %s: %w", o.name, err))
	}
	library, err := libraryRoot(o.root, cfg.Paths.Root)
	if err != nil {
		return err
	}
	if overlaps(root, library) {
		return usageErr(fmt.Errorf("mirror %s: %s overlaps the library at %s", o.name, root, library))
	}

	m.Root = root
	s := mirror.FromConfig(o.name, m, cfg.Art)
	s.Reencode = o.reencode
	fl := flac.Helper{Path: cfg.Helpers.FLAC}
	c, err := cache.Default()
	if err != nil {
		return failureErr(err)
	}
	y := &mirror.Syncer{
		Settings: s, Library: library,
		Read: func(ctx context.Context, dir string) (*inspect.Album, error) {
			return inspect.Read(ctx, dir, inspect.Options{FLAC: fl})
		},
	}
	if !o.full {
		y.Snapshots = &mirror.Snapshots{Cache: c, Settings: s, Library: library}
	}
	var sync *mirror.Sync
	err = a.withFirstProgress(func(p *progress) (err error) {
		y.Progress = p
		sync, err = y.Plan(ctx)
		return err
	})
	if err != nil {
		return failureErr(err)
	}

	return a.runReview(ctx, &reviewLoop{
		view:    func() (screen, bool) { return libraryScreen{&sync.Screen, s.Root, "not synced"}, sync.Changes() },
		yes:     o.yes,
		yesFlag: true,
		apply: func(ctx context.Context) error {
			var res mirror.Result
			err := a.withProgress(func(p *progress) (err error) {
				ex := &mirror.Executor{
					Settings: s, FLAC: fl, LAME: lame.Helper{Path: cfg.Helpers.LAME}, Progress: p, Jobs: o.jobs,
					Done: func(p *mirror.Plan) {
						if err := sync.Done(p); err != nil {
							a.warn("%s: %v", p.Rel, err)
						}
					},
				}
				res, err = ex.Apply(ctx, sync.Plans)
				return err
			})
			fmt.Fprintf(a.stdout, "%s: %s\n", s.Root, resultLine(res))
			for _, f := range res.Failed {
				a.warn("%v", f)
			}
			if err != nil {
				return err
			}
			if len(res.Failed) > 0 {
				return fmt.Errorf("%s not synced", plural(len(res.Failed), "album", "albums"))
			}
			return nil
		},
	}, o.dryRun)
}

// initMirror marks a mirror's root, refusing one that overlaps the
// library.
func (a *app) initMirror(o mirrorOpts, root, configured string) error {
	if library, err := rootDir(o.root, configured); err == nil && overlaps(root, library) {
		return usageErr(fmt.Errorf("mirror %s: %s overlaps the library at %s", o.name, root, library))
	}
	wrote, err := marker.Write(root, marker.Mirror, o.name)
	if err != nil {
		return failureErr(fmt.Errorf("mirror %s: %w", o.name, err))
	}
	if !wrote {
		fmt.Fprintf(a.stdout, "%s: already marked as mirror %s\n", root, o.name)
		return nil
	}
	fmt.Fprintf(a.stdout, "%s: marked as mirror %s\n", root, o.name)
	return nil
}

// overlaps reports whether either path is the other or inside it.
func overlaps(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+string(os.PathSeparator)) || strings.HasPrefix(b, a+string(os.PathSeparator))
}

func resultLine(r mirror.Result) string {
	var parts []string
	for _, c := range []struct {
		n    int
		what string
	}{
		{r.Encoded, "encoded"}, {r.Copied, "copied"}, {r.Written, "written"}, {r.Moved, "moved"}, {r.Removed, "removed"},
	} {
		if c.n > 0 {
			parts = append(parts, plural(c.n, "file", "files")+" "+c.what)
		}
	}
	if r.Covers > 0 {
		parts = append(parts, plural(r.Covers, "cover", "covers")+" written")
	}
	if r.Pruned > 0 {
		parts = append(parts, plural(r.Pruned, "directory", "directories")+" removed")
	}
	if len(parts) == 0 {
		return "nothing written"
	}
	return strings.Join(parts, ", ")
}
