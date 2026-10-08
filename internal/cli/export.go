package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/export"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/helper"
	"github.com/belak/turnip/internal/roots"
)

// maxUnowned bounds the unowned files a proposal lists by name.
const maxUnowned = 10

func (a *app) exportCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("export").SetParent(parent)
	var m modeFlags
	m.register(flags)
	prune := flags.Bool(0, "prune", "with --apply, also delete outputs of forgotten albums")
	return &ff.Command{
		Name:      "export",
		Usage:     "turnip export [--dry-run | --apply [--prune]] PROFILE",
		ShortHelp: "bring a profile's MP3 tree up to date",
		LongHelp: "Makes the profile's tree match desired state from the catalog, not the\n" +
			"master's tags: per track, encodes (flac -d, then lame with the profile's\n" +
			"encoder_args) when the output is missing or its audio, encoder\n" +
			"arguments, or helper versions changed; retags when only tags, art, or\n" +
			"gain changed; moves when only its path changed. Each album with master\n" +
			"art gets a baseline JPEG cover.jpg, also embedded. ReplayGain is\n" +
			"measured on the MP3s themselves.\n\n" +
			"Albums with audio the encoder does not take (not stereo 44.1 or 48 kHz,\n" +
			"16- or 24-bit) are skipped whole, and the export exits 1 while they\n" +
			"remain. Outputs of forgotten albums are proposed for pruning; the\n" +
			"interactive approval covers them, and --apply needs --prune too. Files\n" +
			"Turnip does not own are reported and never touched.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("export needs one PROFILE, such as mp3"))
			}
			md, err := a.resolve(m)
			if err != nil {
				return err
			}
			return a.export(ctx, md, args[0], *prune)
		},
	}
}

func (a *app) export(ctx context.Context, md mode, name string, prune bool) error {
	s, err := a.openWriter(ctx, writerOpts{configGate: true})
	if err != nil {
		return err
	}
	defer s.Close()
	pl, err := s.profilePlanner(ctx, name, false)
	if err != nil {
		return err
	}
	if err := roots.Check(ctx, s.db.Q, config.ProfileKind(name), pl.Profile.Root.Path); err != nil {
		return usageErr(err)
	}
	if err := pl.Profile.Root.ClearStaging(); err != nil {
		return failureErr(err)
	}
	pl.Prune = md != applyMode || prune

	albums, err := catalog.Load(ctx, s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	outputs, err := s.db.Q.ListOutputs(ctx, name)
	if err != nil {
		return failureErr(err)
	}
	analysis, err := s.db.Q.ListOutputAnalysis(ctx, name)
	if err != nil {
		return failureErr(err)
	}
	plan := pl.Plan(albums, outputs, analysis)
	if err := cacheFormats(ctx, s.db.Q, plan); err != nil {
		return failureErr(err)
	}

	r := &exportRun{app: a, name: name}
	var work, records []*export.AlbumPlan
	for _, p := range plan.Albums {
		if !p.HasWork() && !p.Blocked() {
			if p.NeedsRecord() {
				records = append(records, p)
			}
			continue
		}
		printExportPlan(a.stdout, p)
		fmt.Fprintln(a.stdout)
		if p.Blocked() {
			r.skipped++
			continue
		}
		r.proposed++
		work = append(work, p)
	}
	prunes := printPrunes(a.stdout, plan.Prunes)
	printUnowned(a.stdout, plan)
	for _, err := range plan.UnownedErrs {
		a.warn("%v", err)
	}

	if r.proposed == 0 && r.skipped == 0 && len(prunes) == 0 {
		fmt.Fprintln(a.stdout, "no changes")
	}
	switch md {
	case dryRun:
		work, records, prunes = nil, nil, nil
	case applyMode:
		if !prune && len(prunes) > 0 {
			fmt.Fprintf(a.stdout, "skipped %d prune(s): deleting needs --prune with --apply\n", len(prunes))
			r.prunesSkipped = len(prunes)
			prunes = nil
		}
	case interactive:
		if r.proposed > 0 || len(prunes) > 0 {
			q := fmt.Sprintf("Export %d album(s)", r.proposed)
			if len(prunes) > 0 {
				q += fmt.Sprintf(" and prune %d file(s)", len(prunes))
			}
			if !a.confirm(q + "?") {
				fmt.Fprintln(a.stdout, "nothing applied")
				work, prunes = nil, nil
				r.declined = true
			}
		}
	}

	ex := &export.Executor{Planner: pl, DB: s.db}
	work = append(records, work...)
	for _, pr := range prunes {
		if ctx.Err() != nil {
			r.interrupted = true
			break
		}
		if err := ex.Prune(context.WithoutCancel(ctx), pr); err != nil {
			a.warn("%v", err)
			plan.PruneFailed(pr)
			r.pruneFailed++
			continue
		}
		r.pruned++
	}
	for i, p := range work {
		if r.interrupted {
			break
		}
		if !p.HasWork() {
			if err := ex.Record(context.WithoutCancel(ctx), p); err != nil {
				a.warn("%s: %v", p.Dir, err)
				r.failed++
			}
			continue
		}
		fmt.Fprintf(a.stderr, "turnip: exporting %s (%d/%d)\n", p.Dir, i+1-len(records), len(work)-len(records))
		err := ex.Apply(ctx, p)
		if errors.Is(err, export.ErrInterrupted) {
			r.interrupted = true
			break
		}
		if err != nil {
			a.warn("%s: %v", p.Dir, err)
			r.failed++
			continue
		}
		r.applied++
	}
	return r.finish(ctx, md, ex, len(plan.Prunes))
}

// profilePlanner builds the planner for a configured profile. cached plans
// from catalog state alone.
func (s *session) profilePlanner(ctx context.Context, name string, cached bool) (*export.Planner, error) {
	prof, ok := s.cfg.Profiles[name]
	if !ok {
		names := slices.Sorted(maps.Keys(s.cfg.Profiles))
		if len(names) == 0 {
			return nil, usageErr(fmt.Errorf("no profile %q: the config has no [profiles] section", name))
		}
		return nil, usageErr(fmt.Errorf("no profile %q in the config; configured: %s", name, strings.Join(names, ", ")))
	}
	root, err := fsafe.NewRoot(prof.Root)
	if err != nil {
		return nil, usageErr(err)
	}
	var helpers export.Helpers = helper.NewVersions(ctx)
	if cached {
		helpers = unknownHelpers{}
	}
	return &export.Planner{
		Profile: export.Profile{
			Name: name, Root: root, EncoderArgs: prof.EncoderArgs, ArtMax: prof.ArtMax, Quality: s.cfg.Art.JPEGQuality,
		},
		Master: s.master, Policy: s.policy, Helpers: helpers, Cached: cached,
	}, nil
}

// unknownHelpers runs no helper: cached plans leave helper versions out of
// the encode-key comparison, so a helper upgrade shows in export, not in
// status.
type unknownHelpers struct{}

func (unknownHelpers) Get(string) (string, error) { return "", nil }

// cacheFormats stores master formats read while probing. Observation
// caches may fill even in preview.
func cacheFormats(ctx context.Context, q *dbq.Queries, plan *export.Plan) error {
	for _, p := range plan.Albums {
		for _, id := range slices.Sorted(maps.Keys(p.Formats)) {
			f := p.Formats[id]
			if err := q.SetTrackFormat(ctx, dbq.SetTrackFormatParams{
				SampleRate: int64(f.SampleRate), BitDepth: int64(f.BitDepth), Channels: int64(f.Channels), ID: id,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

type exportRun struct {
	app  *app
	name string

	proposed, applied, skipped, failed int
	pruned, prunesSkipped, pruneFailed int
	interrupted, declined              bool
}

func (r *exportRun) finish(ctx context.Context, md mode, ex *export.Executor, prunes int) error {
	a := r.app
	if ctx.Err() != nil && md != dryRun {
		r.interrupted = true
	}
	if r.proposed > 0 || r.skipped > 0 {
		fmt.Fprintf(a.stdout, "%d album(s) to export: %d applied, %d skipped, %d failed; %d file operations\n",
			r.proposed+r.skipped, r.applied, r.skipped, r.failed, ex.Done)
	}
	if prunes > 0 && md != dryRun && !r.declined {
		fmt.Fprintf(a.stdout, "%d prune(s): %d done, %d skipped, %d failed\n", prunes, r.pruned, r.prunesSkipped, r.pruneFailed)
	}
	if r.interrupted {
		a.warn("interrupted; the rest is out of date. Run turnip export %s to finish", r.name)
	}
	if r.interrupted || r.skipped > 0 || r.failed > 0 || r.prunesSkipped > 0 || r.pruneFailed > 0 {
		return failureErr(errPartial)
	}
	return nil
}

func printExportPlan(w io.Writer, p *export.AlbumPlan) {
	m := p.Meta
	year := ""
	if m.Year != 0 {
		year = fmt.Sprintf(" (%d)", m.Year)
	}
	source := "as-is"
	if p.Album.Row.Matched == 1 {
		source = "mb:" + p.Album.Row.MbAlbumid
	}
	fmt.Fprintf(w, "== %s\n   %s%s, %s, %s\n", dash(p.Dir), dash(m.Album), year, dash(m.AlbumArtist), source)
	if n := len(p.Transfers); n > 0 {
		fmt.Fprintf(w, "  claim     %d output(s) of a forgotten album at this album's paths\n", n)
	}
	unchanged := 0
	for _, t := range p.Tracks {
		name := filepath.Base(t.To)
		if name == "." {
			name = filepath.Base(t.Track.Row.Path)
		}
		switch {
		case t.Encode:
			fmt.Fprintf(w, "  encode    %s: %s\n", name, t.Reason)
		case t.Retag && t.Reason != "":
			fmt.Fprintf(w, "  retag     %s: %s\n", name, t.Reason)
		case t.Retag:
			fmt.Fprintf(w, "  retag     %s: %s\n", name, strings.Join(t.Changes, " "))
		case t.Record:
			fmt.Fprintf(w, "  record    %s: already written\n", name)
		default:
			if !t.Move() {
				unchanged++
			}
		}
		if t.Move() {
			fmt.Fprintf(w, "  move      %s\n            -> %s\n", t.From, t.To)
		}
	}
	if unchanged > 0 && !p.Blocked() {
		fmt.Fprintf(w, "  unchanged %d track(s)\n", unchanged)
	}
	if p.Measure {
		fmt.Fprintf(w, "  measure   ReplayGain on %d output(s)\n", len(p.Tracks))
	}
	if c := p.Cover; c != nil {
		if c.Write {
			fmt.Fprintf(w, "  cover     %s: %s\n", filepath.Base(c.To), c.Reason)
		}
		if c.Move() {
			fmt.Fprintf(w, "  cover     %s -> %s\n", c.From, c.To)
		}
	}
	for _, n := range p.Notes {
		fmt.Fprintf(w, "  note      %s\n", n)
	}
	if p.Skip != "" {
		fmt.Fprintf(w, "  skipped   %s\n", p.Skip)
	}
	for _, b := range p.Blockers {
		fmt.Fprintf(w, "  blocked   %s\n", b)
	}
}

// printPrunes lists the prunes and returns them.
func printPrunes(w io.Writer, prunes []*export.Prune) []*export.Prune {
	if len(prunes) == 0 {
		return nil
	}
	fmt.Fprintln(w, "== outputs of forgotten albums")
	for _, pr := range prunes {
		switch {
		case pr.Missing:
			fmt.Fprintf(w, "  drop      %s: already gone\n", pr.Output.Path)
		case pr.Keep:
			fmt.Fprintf(w, "  disown    %s: not the file Turnip wrote; left in place\n", pr.Output.Path)
		default:
			fmt.Fprintf(w, "  prune     %s\n", pr.Output.Path)
		}
	}
	fmt.Fprintln(w)
	return prunes
}

func printUnowned(w io.Writer, plan *export.Plan) {
	if len(plan.Unowned) == 0 {
		return
	}
	fmt.Fprintf(w, "unowned: %d file(s) in the profile root that Turnip does not own; left in place\n", len(plan.Unowned))
	for i, path := range plan.Unowned {
		if i == maxUnowned {
			fmt.Fprintf(w, "  ... and %d more; see turnip doctor --scan\n", len(plan.Unowned)-maxUnowned)
			break
		}
		fmt.Fprintf(w, "  unowned   %s\n", path)
	}
	fmt.Fprintln(w)
}
