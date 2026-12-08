package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/importer"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
)

type importOpts struct {
	fixOpts
	// move and copy override import.move; resolved, move is the choice.
	move, copy bool
	// discPerFolder reads every folder in SRC holding audio as a disc.
	discPerFolder bool
}

func (a *app) importCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("import").SetParent(parent)
	var o importOpts
	o.flags(flags)
	o.keepFlag(flags)
	o.compressFlag(flags)
	flags.StringVar(&o.root, 0, "root", "", "use `ROOT` as the library root (default paths.root)")
	flags.BoolVar(&o.move, 0, "move", "remove what was copied from the rip once the import is done (default import.move)")
	flags.BoolVar(&o.copy, 0, "copy", "leave the rip as it is, whatever import.move says")
	flags.BoolVar(&o.discPerFolder, 0, "disc-per-folder", "read every folder in SRC holding audio as a disc, whatever its name")
	return &ff.Command{
		Name:      "import",
		Usage:     "turnip import [FLAGS] SRC",
		ShortHelp: "bring a new rip into the library",
		LongHelp: "Brings a rip into the library: plans fix on SRC and shows the change\n" +
			"screen, then on approval copies SRC into the library, fixes the copy,\n" +
			"and moves it to its path. SRC itself is only read. Use --release or\n" +
			"--local when the rip's tags name no release and you would rather not\n" +
			"search.\n" +
			"\n" +
			"Audio in a folder in SRC is an error unless --disc-per-folder reads\n" +
			"each folder directly in SRC as a disc (CD1/, CD2/). A track without a\n" +
			"DISCNUMBER tag takes its folder's place in name order as its disc.\n" +
			"The tracks move up into the album directory; each folder keeps its\n" +
			"other files.\n" +
			"\n" +
			"The copy holds the audio, turnip.toml, and the other files that\n" +
			"import.include_sidecars and import.exclude_sidecars let through. With\n" +
			"--move, or import.move unless --copy, what was copied is then removed\n" +
			"from SRC. An album already in the library is an error, and SRC is left\n" +
			"alone; running import again finishes one that was interrupted.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("import needs one SRC"))
			}
			return a.importAlbum(ctx, args[0], o)
		},
	}
}

func (a *app) importAlbum(ctx context.Context, arg string, o importOpts) error {
	req, err := o.request()
	if err != nil {
		return err
	}
	if o.move && o.copy {
		return usageErr(errors.New("--move and --copy are mutually exclusive"))
	}
	s, err := a.openWith(ctx, arg, o.discPerFolder)
	if err != nil {
		return err
	}
	o.move = o.move || s.cfg.Import.Move && !o.copy
	root, err := s.root(o.root)
	if err != nil {
		return err
	}
	src := s.album.Dir
	if importer.Under(root, src) {
		return usageErr(fmt.Errorf("%s is already under the root %s; run turnip fix", src, root))
	}
	staging := importer.Staging(root, src)

	// Before asking for a release: where the rip's own tags put it may
	// already hold its audio.
	r, err := paths.New(s.cfg.Paths)
	if err != nil {
		return usageErr(err)
	}
	if guess := importer.TagTarget(s.album, s.cur.PathLayers(len(s.album.Files)), r, root); guess != "" {
		if already, err := importer.Existing(ctx, guess, s.album, s.flac); err == nil && already {
			return alreadyImported(src, guess)
		}
	}

	tp, err := a.newTagPlanner(ctx, s, req, o.refresh)
	if err != nil {
		return err
	}
	fp, err := s.newFixPlanner(ctx, tp, root, fix.ImportRip, o.compress(s))
	if err != nil {
		return err
	}

	target := fp.plan.Rename.Target
	if already, err := importer.Existing(ctx, target, s.album, s.flac); err != nil {
		return failureErr(err)
	} else if already {
		return alreadyImported(src, target)
	}

	// What the copy takes and leaves follows the plan, since an edit can
	// change art's choice; art's own files are in neither.
	sel := func() (copied, left []string) {
		return importer.Select(s.album, s.cfg.Import, fp.plan.Art.Uses)
	}
	return a.runReview(ctx, &reviewLoop{
		plan: func() (*review.Album, bool) {
			copied, left := sel()
			var removed []string
			if o.move {
				removed = append(slices.Clone(copied), fp.plan.Art.Uses...)
			}
			screen := importer.Screen(fp.plan.Screen, src, s.album, copied, left, removed)
			return &screen, true
		},
		proposed:  func() []byte { return fp.tp.plan.Proposed },
		hints:     func() []intent.RefTable { return fp.tp.plan.Hints },
		current:   func() []byte { return fp.tp.plan.Current },
		replan:    fp.replan,
		choose:    func(ctx context.Context) error { return a.chooseAgainFix(ctx, fp) },
		canChoose: tp.canChoose,
		apply: func(ctx context.Context) error {
			copied, left := sel()
			var target string
			err := a.withProgress(func(p *progress) error {
				if err := (importer.Copier{FLAC: s.flac, Progress: p}).Copy(ctx, s.album, copied, staging); err != nil {
					return err
				}
				p.end(true)
				onCopy, err := a.planCopy(ctx, fp, staging)
				if err == nil && !importer.Same(fp.plan, onCopy.plan) {
					err = fmt.Errorf("%s changed since it was reviewed; nothing was applied, run import again", src)
				}
				if err != nil {
					return errors.Join(err, importer.RemoveStaging(root, staging))
				}
				// The staged copy is disposable, so its files are written
				// in place rather than through another copy.
				ex := a.fixExecutor(onCopy.s, p)
				ex.Writer.InPlace = true
				target = onCopy.plan.Rename.To
				if _, err := ex.Apply(ctx, onCopy.plan); err != nil || !o.move {
					return err
				}
				if err := removeSource(p, src, append(copied, fp.plan.Art.Uses...)); err != nil {
					return fmt.Errorf("imported to %s/, but %w", target, err)
				}
				return nil
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(a.stdout, "imported: %s/\n", target)
			if o.move {
				a.leftInRip(left)
			}
			return nil
		},
	}, o.approval)
}

// planCopy plans fix again on the staged copy, as fp was planned on the
// source, with what art found there.
func (a *app) planCopy(ctx context.Context, fp *fixPlanner, staging string) (*fixPlanner, error) {
	s := *fp.s
	if err := s.read(ctx, staging); err != nil {
		return nil, err
	}
	if err := s.readIntent(); err != nil {
		return nil, err
	}
	env := fp.env
	env.Phase, env.Rip = fix.ImportCopy, fp.plan.Art.Rip()
	in, plan, err := importer.PlanCopy(ctx, env, s.album, s.cur, fp.tp.in)
	if err != nil {
		return nil, failureErr(err)
	}
	return &fixPlanner{s: &s, tp: &tagPlanner{s: &s, in: in, plan: plan.Tag}, env: env, plan: plan}, nil
}

// alreadyImported refuses an import whose album is already at its
// target: nothing is written, and the rip is left as it is.
func alreadyImported(src, target string) error {
	return failureErr(fmt.Errorf("%s: already imported to %s/; nothing done", src, target))
}

// removeSource is --move's step: it removes the files import took from
// src.
func removeSource(p *progress, src string, files []string) error {
	p.Step("cleanup", retag.Files(len(files))+" from the rip", 0)
	if err := importer.RemoveSource(src, files); err != nil {
		return fmt.Errorf("removing the rip's files failed: %w", err)
	}
	return nil
}

// leftInRip names the files --move left in the rip, which import did not
// take.
func (a *app) leftInRip(left []string) {
	if len(left) > 0 {
		fmt.Fprintf(a.stdout, "left in the rip: %s\n", strings.Join(left, ", "))
	}
}
