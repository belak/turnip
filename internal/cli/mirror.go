package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/peterbourgon/ff/v4"
	"github.com/peterbourgon/ff/v4/ffval"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/lame"
	"github.com/belak/turnip/internal/marker"
	"github.com/belak/turnip/internal/mirror"
)

type mirrorOpts struct {
	root, name     string
	jobs           int
	reencode, full bool
	approval
}

func (a *app) mirrorCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("mirror").SetParent(parent)
	var o mirrorOpts
	describedFlag(flags, ff.FlagConfig{LongName: "mirror", Placeholder: "NAME", Value: ffval.NewValueDefault(&o.name, config.DefaultMirror), Usage: "sync the mirror called NAME (default mirrors.default)"})
	flags.StringVar(&o.root, 0, "root", "", "use `ROOT` as the library root (default paths.root)")
	o.approvalFlags(flags)
	flags.BoolVar(&o.reencode, 0, "reencode", "encode every file again, whatever settings it was encoded with")
	describedFlag(flags, ff.FlagConfig{LongName: "jobs", Placeholder: "N", Value: ffval.NewValue(&o.jobs), Usage: "encode N files at once (default one per CPU)"})
	flags.BoolVar(&o.full, 0, "full", "read every album, even those unchanged since the last sync")
	return &ff.Command{
		Name:      "mirror",
		Usage:     "turnip mirror [FLAGS]",
		ShortHelp: "keep an MP3 copy of the library in sync",
		LongHelp: "Syncs a mirror: an MP3 for each FLAC in the library, at the same path\n" +
			"under the mirror's root, with the same tags, ReplayGain, and cover.\n" +
			"Only new audio, or audio with new lame settings, is encoded; a tag\n" +
			"change is a retag and a moved album a move. Albums gone from the\n" +
			"library are removed from the mirror, and files the mirror did not\n" +
			"write are left alone.\n" +
			"\n" +
			"Mirrors are the config's [mirrors.NAME] tables; --mirror picks one.\n" +
			"Before the first sync, turnip init --mirror NAME marks the mirror's\n" +
			"root. Albums unchanged since the last sync are not read again;\n" +
			"--full reads them all.",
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
	if err := marker.Check(root, marker.Mirror, o.name); err != nil {
		if errors.Is(err, marker.ErrMissing) {
			return failureErr(fmt.Errorf("mirror %s: no %s in %s; is it mounted? (turnip init --mirror %s marks a new mirror)", o.name, marker.Mirror, root, o.name))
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
		view: func() (screen, bool) { return libraryScreen{&sync.Screen, s.Root, "not synced"}, sync.Changes() },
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
	}, o.approval)
}

// initMirror marks a mirror's root, refusing one that overlaps the
// library.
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
