package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/importer"
	"github.com/belak/turnip/internal/paths"
)

type importOpts struct {
	release string
	local   bool
	move    bool
	dryRun  bool
}

func (a *app) importCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("import").SetParent(parent)
	var o importOpts
	flags.StringVar(&o.release, 0, "release", "", "match to this MusicBrainz release `ID or URL`")
	flags.BoolVar(&o.local, 0, "local", "import without a MusicBrainz release, from the files' tags")
	flags.BoolVar(&o.move, 0, "move", "remove the source after a verified copying import")
	flags.BoolVar(&o.dryRun, 'n', "dry-run", "show the change screens and stop")
	return &ff.Command{
		Name:      "import",
		Usage:     "turnip import [--release ID|URL] [--local] [--move] [-n] DIR ...",
		ShortHelp: "match albums, record them, copy them into the library, and fix them",
		LongHelp: "Each album directory at or under DIR is one album: one directory,\n" +
			"one release, every FLAC file mapped to a track on it. The release\n" +
			"is --release, else the MUSICBRAINZ_ALBUMID the files agree on, else\n" +
			"asked for (a release ID or URL, l for local, s to skip). Tags come\n" +
			"from MusicBrainz; the rip's own tags are discarded, and any value\n" +
			"about to be lost is shown. --local takes every field from the files'\n" +
			"tags instead.\n\n" +
			"The change screen always waits for approval: [a] apply, [d]\n" +
			"different match, [l] local, [s] skip, [v] show all. On approval the\n" +
			"album is recorded and, unless DIR is already under the master root,\n" +
			"copied whole to its template path through staging; the source is\n" +
			"never modified, and --move removes it after the import. Then the\n" +
			"album is fixed. A template path that exists is an error. Albums\n" +
			"already imported are skipped. Without a terminal, only albums with a\n" +
			"release ID where every file maps are imported.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			return a.importDirs(ctx, args, o)
		},
	}
}

func (a *app) importDirs(ctx context.Context, args []string, o importOpts) error {
	if len(args) == 0 {
		return usageErr(errors.New("import needs at least one DIR"))
	}
	if o.release != "" && o.local {
		return usageErr(errors.New("--release and --local are mutually exclusive"))
	}
	releaseID := ""
	if o.release != "" {
		id, err := importer.ParseReleaseID(o.release)
		if err != nil {
			return usageErr(err)
		}
		releaseID = id
	}
	s, err := a.openWriter(ctx)
	if err != nil {
		return err
	}
	defer s.Close()

	albums, err := catalog.Load(ctx, s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	others := map[string]int64{}
	for _, al := range albums {
		others[paths.Fold(al.Path)] = al.ID
	}
	pl := &fix.Planner{
		Root: s.master, Renderer: s.renderer, Art: art.FromConfig(s.cfg.Art),
		ReplayGain: s.cfg.Analysis.ReplayGain, Others: others,
	}
	im := &importer.Importer{
		Master: s.master, DB: s.db, MB: a.musicBrainz(), Planner: pl,
		Art: art.FromConfig(s.cfg.Art), Sidecars: s.cfg.Sidecars,
	}

	var cands []*importer.Candidate
	failed := 0
	for _, dir := range args {
		found, skips, err := im.Discover(ctx, dir)
		if err != nil {
			return usageErr(err)
		}
		for _, sk := range skips {
			fmt.Fprintf(a.stdout, "skipped %s: %s\n", sk.Dir, sk.Reason)
			if !strings.HasPrefix(sk.Reason, "already ") {
				failed++
			}
		}
		cands = append(cands, found...)
	}
	if releaseID != "" && len(cands) > 1 {
		return usageErr(fmt.Errorf("--release names one release, but %d albums were found", len(cands)))
	}

	ex := &fix.Executor{Root: s.master, DB: s.db}
	imported, skipped := 0, 0
	for _, c := range cands {
		if ctx.Err() != nil {
			break
		}
		switch a.importOne(ctx, im, pl, ex, c, o, releaseID) {
		case outcomeImported:
			imported++
		case outcomeSkipped:
			skipped++
		case outcomeFailed:
			failed++
		case outcomeQuit:
			skipped++
		}
	}

	parts := []string{plural(skipped, "album skipped", "albums skipped")}
	if !o.dryRun {
		parts = append([]string{plural(imported, "album imported", "albums imported")}, parts...)
	}
	if failed > 0 {
		parts = append(parts, plural(failed, "album not imported", "albums not imported"))
	}
	fmt.Fprintln(a.stdout, strings.Join(parts, ", "))
	if failed > 0 {
		return failureErr(errPartial)
	}
	if ctx.Err() != nil {
		return failureErr(fix.ErrInterrupted)
	}
	return nil
}

type outcome uint8

const (
	outcomeImported outcome = iota
	outcomeSkipped
	outcomeFailed
	outcomeQuit
)

// importOne decides, reviews, and imports one album.
func (a *app) importOne(ctx context.Context, im *importer.Importer, pl *fix.Planner, ex *fix.Executor,
	c *importer.Candidate, o importOpts, releaseID string,
) outcome {
	label := c.Label()
	auto := false
	switch {
	case o.local:
		if err := im.ChooseLocal(ctx, c); err != nil {
			a.warn("%s: %v", label, err)
			return outcomeFailed
		}
		auto = true
	default:
		id := releaseID
		if id == "" {
			id = c.TagReleaseID()
		}
		if id != "" {
			if err := im.ChooseRelease(ctx, c, id); err != nil {
				a.warn("%s: %v", label, err)
				if !a.tty {
					return outcomeFailed
				}
			} else {
				auto = true
			}
		}
	}

	if !a.tty {
		if !c.Decided() {
			fmt.Fprintf(a.stdout, "skipped %s: no release ID in its tags; pass --release or --local, or run on a terminal\n", label)
			return outcomeFailed
		}
		if len(c.Plan.Errs) > 0 {
			a.planErrors(label, c.Plan)
			return outcomeFailed
		}
		a.screen(c.Plan.Review(), false)
		if o.dryRun || !auto {
			return outcomeSkipped
		}
		return a.commit(ctx, im, pl, ex, c, o)
	}

	for {
		if !c.Decided() {
			if !a.chooseRelease(ctx, im, c) {
				return outcomeSkipped
			}
			continue
		}
		var key string
		if len(c.Plan.Errs) > 0 {
			a.planErrors(label, c.Plan)
			key = a.ask([]choice{{"d", "different match"}, {"l", "local"}, {"s", "skip"}})
		} else if o.dryRun {
			a.screen(c.Plan.Review(), false)
			return outcomeSkipped
		} else {
			key = a.reviewImport(c)
		}
		switch key {
		case "a":
			return a.commit(ctx, im, pl, ex, c, o)
		case "d":
			if !a.chooseRelease(ctx, im, c) {
				return outcomeSkipped
			}
		case "l":
			if err := im.ChooseLocal(ctx, c); err != nil {
				a.warn("%s: %v", label, err)
				return outcomeFailed
			}
		default:
			return outcomeSkipped
		}
	}
}

// reviewImport shows an import's change screen until it gets an answer.
func (a *app) reviewImport(c *importer.Candidate) string {
	all := false
	for {
		a.screen(c.Plan.Review(), all)
		choices := []choice{{"a", "apply"}, {"d", "different match"}}
		if !c.Local {
			choices = append(choices, choice{"l", "local"})
		}
		choices = append(choices, choice{"s", "skip"}, choice{"v", "show all"})
		key := a.ask(choices)
		if key != "v" {
			return key
		}
		all = !all
	}
}

// chooseRelease asks for a release ID or URL, local, or skip, until one
// takes. It returns false to skip the album.
func (a *app) chooseRelease(ctx context.Context, im *importer.Importer, c *importer.Candidate) bool {
	fmt.Fprintf(a.stderr, "%s: %d files\n", c.Label(), len(c.Files.Files))
	for {
		answer, ok := a.prompt("Release ID or URL, [l] local, [s] skip:")
		if !ok {
			return false
		}
		switch strings.ToLower(answer) {
		case "":
			continue
		case "s":
			return false
		case "l":
			if err := im.ChooseLocal(ctx, c); err != nil {
				a.warn("%v", err)
				return false
			}
			return true
		}
		id, err := importer.ParseReleaseID(answer)
		if err == nil {
			err = im.ChooseRelease(ctx, c, id)
		}
		if err != nil {
			a.warn("%v", err)
			continue
		}
		return true
	}
}

func (a *app) planErrors(label string, p *fix.Plan) {
	for _, e := range p.Errs {
		a.warn("%s: %s", label, e)
	}
}

// commit records and copies an approved album, then fixes it.
func (a *app) commit(ctx context.Context, im *importer.Importer, pl *fix.Planner, ex *fix.Executor,
	c *importer.Candidate, o importOpts,
) outcome {
	label := c.Label()
	al, err := im.Commit(ctx, c)
	if err != nil {
		a.warn("%s: %v", label, err)
		return outcomeFailed
	}
	pl.Others[paths.Fold(al.Path)] = al.ID
	p := pl.Plan(ctx, al)
	if len(p.Errs) > 0 {
		a.planErrors(al.Path, p)
		a.warn("%s: imported, but not fixed; run turnip fix after resolving this", al.Path)
		return outcomeFailed
	}
	if err := ex.Apply(ctx, p); err != nil {
		a.warn("%s: imported, but fix failed: %v", al.Path, err)
		return outcomeFailed
	}
	fmt.Fprintf(a.stdout, "imported %s/\n", p.Dir)
	if o.move {
		left, err := im.RemoveSource(c)
		if err != nil {
			a.warn("%s: removing the source: %v", label, err)
			return outcomeFailed
		}
		if len(left) > 0 {
			a.warn("%s: left in place, not imported: %s", label, strings.Join(left, ", "))
		}
	}
	return outcomeImported
}
