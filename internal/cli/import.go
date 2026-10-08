package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/apply"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/editdoc"
	"github.com/belak/turnip/internal/importer"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/scan"
)

func (a *app) importCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("import").SetParent(parent)
	var m modeFlags
	m.register(flags)
	release := flags.String(0, "release", "", "match the album to the MusicBrainz release `MBID` (one album only)")
	noCache := flags.Bool(0, "no-cache", "refetch MusicBrainz data instead of using cached responses")
	return &ff.Command{
		Name:      "import",
		Usage:     "turnip import [--dry-run | --apply] [--release MBID] [--no-cache] PATH...",
		ShortHelp: "match albums to MusicBrainz, review, and add them to the master",
		LongHelp: "Each PATH is an album directory or a directory of album directories.\n" +
			"Under the master root, uncatalogued album directories at any depth are\n" +
			"imported in place: their files are rewritten where they are. Elsewhere\n" +
			"the album is copied into the master and the source is never changed;\n" +
			"a source already imported is skipped.\n\n" +
			"Each album is matched by --release, then by the release ID in its tags,\n" +
			"then, for a copy, by a ranked MusicBrainz search. The review shows the\n" +
			"candidates, every file's disposition, and the tag and path changes,\n" +
			"then offers Import this album / Edit / Different match / As-is / Skip.\n" +
			"An in-place review asks about each field where the files differ from\n" +
			"MusicBrainz; keeping the file's value pins it.\n\n" +
			"--apply imports only albums matched by a release ID with every file\n" +
			"mapped and, in place, no differences; everything else is skipped with\n" +
			"the command to rerun.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) == 0 {
				return usageErr(errors.New("import needs at least one PATH"))
			}
			if *release != "" && !mb.IsMBID(*release) {
				return usageErr(fmt.Errorf("--release: %q is not a MusicBrainz release ID", *release))
			}
			if *release != "" && len(args) != 1 {
				return usageErr(errors.New("--release needs exactly one PATH"))
			}
			md, err := a.resolve(m)
			if err != nil {
				return err
			}
			return a.runImport(ctx, md, args, *release, *noCache)
		},
	}
}

// importAlbum is one album found by discovery.
type importAlbum struct {
	scan scan.Album
	copy bool
}

func (a *app) runImport(ctx context.Context, md mode, args []string, release string, noCache bool) error {
	s, err := a.openWriter(ctx, writerOpts{configGate: true, writesMaster: true})
	if err != nil {
		return err
	}
	defer s.Close()

	type target struct {
		abs  string
		copy bool
	}
	var targets []target
	for _, arg := range args {
		abs, err := filepath.Abs(arg)
		if err == nil {
			abs, err = filepath.EvalSymlinks(abs)
		}
		if err != nil {
			return usageErr(fmt.Errorf("%s: %w", arg, err))
		}
		if info, err := os.Stat(abs); err != nil || !info.IsDir() {
			return usageErr(fmt.Errorf("%s: not a directory", arg))
		}
		_, inside := s.master.Rel(abs)
		inside = inside || abs == s.master.Path
		if !inside && contains(abs, s.master.Path) {
			return usageErr(fmt.Errorf("%s contains the master root", arg))
		}
		targets = append(targets, target{abs: abs, copy: !inside})
	}

	albums, err := catalog.Load(ctx, s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	im := &importer.Importer{
		Root: s.master, Policy: s.policy, Sidecars: s.cfg.Sidecars, Catalog: albums,
		MB: a.musicBrainz(s, noCache), Prefs: s.prefs(),
	}
	ex := &apply.Executor{Root: s.master, DB: s.db}
	r := &importRun{app: a, mode: md, s: s, im: im, ex: ex}

	var found []importAlbum
	for _, t := range targets {
		var res *scan.Result
		if t.copy {
			res = scan.WalkOne(t.abs)
		} else {
			res = scan.Walk(t.abs)
		}
		for _, err := range res.Errs {
			a.warn("%v", err)
			r.failed++
		}
		for _, n := range res.Nested {
			a.warn("audio below an album directory, not imported: %s", r.display(n))
			r.failed++
		}
		for _, n := range res.Unsupported {
			a.warn("unsupported layout, not imported: %s mixes CD1/Disc 2-style directories with others", r.display(n))
			r.failed++
		}
		for _, n := range res.Deep {
			a.warn("audio more than one directory below PATH, not imported: %s; import that directory instead", n)
			r.failed++
		}
		for _, sa := range res.Albums {
			found = append(found, importAlbum{scan: sa, copy: t.copy})
		}
	}
	if release != "" && len(found) != 1 {
		return usageErr(fmt.Errorf("--release matches one album, but %s holds %d", args[0], len(found)))
	}

	known, others := im.Known(), im.Dirs()
	for _, f := range found {
		if ctx.Err() != nil {
			r.interrupted = true
			break
		}
		var c *importer.Candidate
		if f.copy {
			if src, err := s.db.Q.GetImportSource(ctx, f.scan.Dir); err == nil {
				fmt.Fprintf(a.stdout, "already imported: %s (album %d)\n", f.scan.Dir, src.AlbumID)
				r.already++
				continue
			}
			c = im.CopyCandidate(ctx, f.scan)
		} else {
			c = im.Candidate(ctx, f.scan, known)
			if c == nil {
				r.catalogued++
				continue
			}
		}
		if c.Ready() {
			im.Match(ctx, c, release, f.copy)
			im.Replan(ctx, c, others)
		}
		r.attempted = false
		if err := r.album(ctx, c, others); err != nil {
			return err
		}
		// A proposal that was not imported reserves nothing. After any
		// import attempt, even one that failed after its commit, later
		// candidates are checked against the catalog as it now is.
		if r.mode != dryRun && r.last != c {
			im.Unclaim(c, others)
		}
		if r.interrupted {
			break
		}
		if r.attempted {
			albums, err := catalog.Load(context.WithoutCancel(ctx), s.db.Q)
			if err != nil {
				return failureErr(err)
			}
			im.Catalog = albums
			known = im.Known()
			maps.Copy(others, im.Dirs())
		}
	}
	if ctx.Err() != nil {
		r.interrupted = true
	}
	return r.summary()
}

// contains reports whether path is dir or inside it.
func contains(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

type importRun struct {
	app  *app
	mode mode
	s    *session
	im   *importer.Importer
	ex   *apply.Executor

	proposed, imported, skipped, blocked, catalogued, already, failed, copied int
	interrupted                                                               bool
	// last is the candidate imported most recently.
	last *importer.Candidate
	// attempted is set when the current candidate's import was started.
	attempted bool
}

func (r *importRun) display(abs string) string {
	if rel, ok := r.s.master.Rel(abs); ok {
		return rel
	}
	return abs
}

// rerun is the command that reviews a skipped album.
func (r *importRun) rerun(c *importer.Candidate) string {
	path := c.Source
	if path == "" {
		path = filepath.Join(r.s.master.Path, c.Dir)
	}
	return fmt.Sprintf("turnip import %q", path)
}

func (r *importRun) album(ctx context.Context, c *importer.Candidate, others map[string]string) error {
	a := r.app
	r.proposed++
	if !c.Ready() {
		r.print(c)
		fmt.Fprintf(a.stdout, "  skipped: blocked\n\n")
		r.blocked++
		return nil
	}

	switch r.mode {
	case dryRun:
		r.print(c)
		if c.Blocked() {
			fmt.Fprintf(a.stdout, "  would skip: blocked\n")
			r.blocked++
		} else if reason := r.im.Unattended(c); reason != "" {
			fmt.Fprintf(a.stdout, "  needs review: %s (--apply would skip it)\n", reason)
		}
		fmt.Fprintln(a.stdout)
		return nil
	case applyMode:
		r.print(c)
		if c.Blocked() {
			fmt.Fprintf(a.stdout, "  skipped: blocked\n\n")
			r.blocked++
			return nil
		}
		if reason := r.im.Unattended(c); reason != "" {
			fmt.Fprintf(a.stdout, "  skipped: %s; review it: %s\n\n", reason, r.rerun(c))
			r.skipped++
			return nil
		}
		return r.run(ctx, c)
	}

	r.print(c)
	for {
		if ctx.Err() != nil {
			r.interrupted = true
			return nil
		}
		if r.decide(ctx, c, others) {
			fmt.Fprintln(a.stdout, "after those choices:")
			r.print(c)
		}
		if ctx.Err() != nil {
			r.interrupted = true
			return nil
		}
		choices := []choice{}
		if !c.Blocked() {
			choices = append(choices, choice{"i", "import this album"})
		}
		choices = append(choices, choice{"e", "edit"}, choice{"d", "different match"})
		if c.Choice.Matched() {
			choices = append(choices, choice{"a", "as-is"})
		}
		choices = append(choices, choice{"s", "skip"})
		fmt.Fprintln(a.stdout)
		answer := a.ask(r.label(c)+":", choices, "s")
		if ctx.Err() != nil {
			r.interrupted = true
			return nil
		}
		switch answer {
		case "i":
			return r.run(ctx, c)
		case "e":
			if err := r.edit(ctx, c); err != nil {
				a.warn("%v", err)
				continue
			}
		case "d":
			if !r.differentMatch(ctx, c) {
				continue
			}
		case "a":
			c.AsIs()
		default:
			if c.Blocked() {
				r.blocked++
				fmt.Fprintf(a.stdout, "skipped %s: blocked\n\n", r.label(c))
				return nil
			}
			r.skipped++
			fmt.Fprintf(a.stdout, "skipped %s\n\n", r.label(c))
			return nil
		}
		r.im.Replan(ctx, c, others)
		r.print(c)
	}
}

func (r *importRun) label(c *importer.Candidate) string {
	if c.Source != "" {
		return c.Source
	}
	return c.Dir
}

// decide asks about every undecided file and, in place, every file → MB
// difference not yet answered. It reports whether it asked anything.
func (r *importRun) decide(ctx context.Context, c *importer.Candidate, others map[string]string) bool {
	a := r.app
	asked := false
	for _, i := range c.Undecided() {
		if ctx.Err() != nil {
			return asked
		}
		asked = true
		l := c.Locals[i]
		free := c.Choice.Map.Free(c.Choice.Release)
		choices := []choice{}
		if len(free) > 0 {
			choices = append(choices, choice{"m", "map to a release track"})
		}
		choices = append(choices, choice{"l", "local track"}, choice{"s", "skip file"})
		q := fmt.Sprintf("%s (%s) maps to no release track:", l.Name, duration(l.Length))
		switch a.ask(q, choices, "l") {
		case "m":
			for j, t := range free {
				fmt.Fprintf(a.stderr, "  %d) %s\n", j+1, trackRef(t))
			}
			line, _ := a.prompt("release track number (empty for a local track):")
			n, err := strconv.Atoi(line)
			if err != nil || n < 1 || n > len(free) {
				c.SetDisposition(i, importer.LocalTrack, "")
				continue
			}
			c.SetDisposition(i, importer.Mapped, free[n-1].Track.ID)
		case "s":
			c.SetDisposition(i, importer.SkipFile, "")
		default:
			c.SetDisposition(i, importer.LocalTrack, "")
		}
	}
	if asked {
		r.im.Replan(ctx, c, others)
	}

	if c.Source == "" && c.Choice.Matched() {
		var pending []importer.Diff
		for _, d := range r.im.Diffs(c) {
			if !c.Choice.Decided[d.Key()] {
				pending = append(pending, d)
			}
		}
		for _, d := range pending {
			if ctx.Err() != nil {
				return asked
			}
			asked = true
			c.Keep(d, a.confirm(fmt.Sprintf("%s: file %s -> MB %s; keep the file value?", diffName(c, d), quoted(d.File), quoted(d.MB))))
		}
		if len(pending) > 0 {
			r.im.Replan(ctx, c, others)
		}
	}
	return asked
}

func diffName(c *importer.Candidate, d importer.Diff) string {
	if d.Track < 0 {
		return d.Field.Name
	}
	return c.Locals[d.Track].Name + " " + d.Field.Name
}

func quoted(v string) string {
	if v == "" {
		return "(none)"
	}
	return cell(strconv.Quote(v))
}

// differentMatch lists the candidates, searching first if needed, and
// lets the user pick one by number or give a release ID. It reports
// whether the choice changed.
func (r *importRun) differentMatch(ctx context.Context, c *importer.Candidate) bool {
	a := r.app
	if err := r.im.Search(ctx, c); err != nil {
		a.warn("search: %v", err)
	}
	printCandidates(a.stderr, c, true)
	line, ok := a.prompt("candidate number or release ID (empty to keep the current proposal):")
	if !ok || line == "" {
		return false
	}
	if n, err := strconv.Atoi(line); err == nil {
		if err := r.im.Choose(ctx, c, n-1); err != nil {
			a.warn("%v", err)
			return false
		}
		return true
	}
	id := line
	if i := strings.LastIndex(line, "/release/"); i >= 0 {
		id = strings.TrimSuffix(line[i+len("/release/"):], "/")
	}
	if err := r.im.ChooseID(ctx, c, id); err != nil {
		a.warn("%v", err)
		return false
	}
	return true
}

// edit opens the proposed album in the editor; changes become pins of
// the proposal.
func (r *importRun) edit(ctx context.Context, c *importer.Candidate) error {
	a := r.app
	dir, err := os.MkdirTemp("", "turnip-import-edit-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, "edit.toml")
	doc := editdoc.Generate(r.s.policy, []*catalog.Album{c.Album})
	text := doc.Text
	for {
		saved, err := a.runEditor(ctx, file, text)
		if err != nil {
			return err
		}
		crash.Point(crash.EditorClosed)
		if ctx.Err() != nil {
			return errors.New("interrupted")
		}
		res, errs := doc.Parse(saved)
		if len(errs) > 0 {
			for _, err := range errs {
				a.warn("%v", err)
			}
			if saved == text {
				return errors.New("the document still has errors; the proposal is unchanged")
			}
			text = editdoc.Reopen(saved, errs)
			continue
		}
		for _, w := range res.Warnings {
			a.warn("%s", w)
		}
		for _, e := range res.Edits {
			c.AddPins(e.Pins, e.Unpins)
		}
		return nil
	}
}

// run imports an approved candidate.
func (r *importRun) run(ctx context.Context, c *importer.Candidate) error {
	a := r.app
	fmt.Fprintf(a.stderr, "turnip: importing %s\n", r.label(c))
	r.attempted = true
	err := r.im.Import(ctx, r.s.db, r.ex, c)
	switch {
	case errors.Is(err, apply.ErrInterrupted) && c.Source != "":
		r.interrupted = true
		a.warn("%s: interrupted; nothing was imported", r.label(c))
		return nil
	case errors.Is(err, apply.ErrInterrupted):
		r.interrupted = true
		a.warn("%s: interrupted; run turnip reconcile to finish it", c.Dir)
		return nil
	case err != nil:
		a.warn("%s: %v", r.label(c), err)
		r.failed++
		return nil
	}
	r.imported++
	r.last = c
	if c.Copy != nil {
		r.copied += len(c.Copy.Tracks) + len(c.Copy.Sidecars)
		if c.Copy.Cover != nil {
			r.copied++
		}
		fmt.Fprintf(a.stdout, "imported %s as %s\n\n", c.Source, c.Copy.Dir)
	} else {
		fmt.Fprintf(a.stdout, "imported %s\n\n", c.Dir)
	}
	return nil
}

func (r *importRun) summary() error {
	a := r.app
	if r.proposed == 0 && r.failed == 0 && !r.interrupted {
		switch {
		case r.already > 0:
			fmt.Fprintf(a.stdout, "no changes (%d source(s) already imported, %d album(s) already catalogued)\n", r.already, r.catalogued)
		default:
			fmt.Fprintf(a.stdout, "no changes (%d album(s) already catalogued)\n", r.catalogued)
		}
		return nil
	}
	fmt.Fprintf(a.stdout, "%d album(s) proposed: %d imported, %d skipped, %d blocked; %d already catalogued, %d source(s) already imported; %d file operations\n",
		r.proposed, r.imported, r.skipped, r.blocked, r.catalogued, r.already, r.ex.Done+r.copied)
	if r.interrupted {
		a.warn("interrupted; remaining albums were not imported")
	}
	if r.failed > 0 || r.blocked > 0 || r.interrupted || (r.skipped > 0 && r.mode == applyMode) {
		return failureErr(errPartial)
	}
	return nil
}

// print writes a candidate's whole proposal.
func (r *importRun) print(c *importer.Candidate) {
	w := r.app.stdout
	if !c.Ready() {
		fmt.Fprintf(w, "== %s\n", r.label(c))
		for _, b := range c.AllBlockers() {
			fmt.Fprintf(w, "  blocked   %s\n", b)
		}
		return
	}
	extra := matchLines(c)
	if c.Copy != nil {
		printCopy(w, c, extra)
	} else {
		printPlanWith(w, c.Plan, true, extra)
		for _, s := range c.Plan.Sidecars {
			if !s.Move() {
				fmt.Fprintf(w, "  %-9s %s\n", s.Kind, s.Name)
			}
		}
	}
	switch {
	case c.CoverSource == "":
		fmt.Fprintf(w, "  cover     none found (status --art lists albums without art)\n")
	case c.CoverSource == "embedded art", c.Copy != nil:
	default:
		fmt.Fprintf(w, "  cover     from %s\n", c.CoverSource)
	}
	for _, l := range c.Left {
		fmt.Fprintf(w, "  left      %s: not catalogued, left in place\n", l)
	}
	for _, b := range append(append([]string{}, c.Blockers...), c.Review...) {
		fmt.Fprintf(w, "  blocked   %s\n", b)
	}
}

// matchLines describes the match and every file's disposition.
func matchLines(c *importer.Candidate) []string {
	var out []string
	ch := c.Choice
	if ch.Matched() {
		rel := ch.Release
		out = append(out, fmt.Sprintf("match     mb:%s %s (%s, %s)", rel.ID, releaseLabel(rel), ch.Source, fetched(ch.Resp)))
	} else {
		out = append(out, "as-is     no MusicBrainz match: every track is imported as an unmatched local track")
	}
	if len(c.Ambiguous) > 0 && !ch.Matched() {
		out = append(out, fmt.Sprintf("ambiguous the files name %d releases (%s); choose one with Different match",
			len(c.Ambiguous), strings.Join(c.Ambiguous, ", ")))
	}
	if len(c.Candidates) > 1 || (len(c.Candidates) == 1 && !ch.Matched()) {
		var b strings.Builder
		printCandidates(&b, c, false)
		out = append(out, strings.Split(strings.TrimRight(b.String(), "\n"), "\n")...)
	}
	for _, n := range c.MatchNotes {
		out = append(out, "note      "+n)
	}

	hinted := map[int][]string{}
	for _, p := range c.Album.Pins {
		if c.IsHint(p) {
			i := int(-1 - p.TrackID.Int64)
			hinted[i] = append(hinted[i], fmt.Sprintf("%s %q", p.Field, p.Value))
		}
	}
	var refs map[string]mb.TrackRef
	if ch.Matched() {
		refs = map[string]mb.TrackRef{}
		for _, t := range ch.Release.Tracks() {
			refs[t.Track.ID] = t
		}
	}
	for i, l := range c.Locals {
		switch ch.Disp[i] {
		case importer.Mapped:
			out = append(out, fmt.Sprintf("track     %s -> %s (by %s)", l.Name, trackRef(refs[ch.Map.Tracks[i]]), ch.Map.By[i]))
		case importer.SkipFile:
			out = append(out, fmt.Sprintf("skip      %s: not imported", l.Name))
		case importer.LocalTrack:
			if ch.Matched() {
				out = append(out, fmt.Sprintf("local     %s: unmatched local track, from its own tags", l.Name))
			}
		default:
			out = append(out, fmt.Sprintf("unmapped  %s (%s): maps to no release track; needs a decision (map, local, or skip)", l.Name, duration(l.Length)))
		}
		if h := hinted[i]; len(h) > 0 {
			out = append(out, fmt.Sprintf("hint      %s: %s, from filename", l.Name, strings.Join(h, ", ")))
		}
	}
	if ch.Matched() {
		for _, t := range ch.Map.Free(ch.Release) {
			out = append(out, fmt.Sprintf("missing   %s: release track not among the files", trackRef(t)))
		}
	}
	return out
}

func fetched(r mb.Response) string {
	if r.Cached {
		return "cached " + ago(r.FetchedAt)
	}
	return "fetched now"
}

func ago(t time.Time) string {
	return age(t.UTC().Format(time.RFC3339Nano))
}

func releaseLabel(r *mb.Release) string {
	artist, _, _ := mb.Flatten(r.ArtistCredit)
	var facts []string
	for _, f := range []string{r.Date, r.Country, r.Formats(), r.Labels()} {
		if f != "" {
			facts = append(facts, f)
		}
	}
	facts = append(facts, fmt.Sprintf("%d tracks", r.TotalTracks()))
	label := fmt.Sprintf("%s - %s [%s]", dash(r.Title), dash(artist), strings.Join(facts, ", "))
	if r.Disambiguation != "" {
		label += " (" + r.Disambiguation + ")"
	}
	return label
}

// printCandidates lists the releases found for an album, marking the
// current proposal.
func printCandidates(w io.Writer, c *importer.Candidate, all bool) {
	if len(c.Candidates) == 0 {
		fmt.Fprintln(w, "  candidates: none found")
		return
	}
	fmt.Fprintln(w, "candidates:")
	for i, mc := range c.Candidates {
		if !all && i >= 5 {
			fmt.Fprintf(w, "            ... %d more (Different match lists them all)\n", len(c.Candidates)-i)
			break
		}
		rel := mc.Release
		if mc.Full != nil {
			rel = mc.Full
		}
		mark := " "
		if c.Choice.Matched() && c.Choice.Release.ID == rel.ID {
			mark = "*"
		}
		fit := ""
		switch {
		case mc.Checked && mc.Fits:
			fit = "; durations fit"
		case mc.Checked:
			fit = "; durations differ"
		}
		fmt.Fprintf(w, "         %s%2d) mb:%s %s (%s%s)\n", mark, i+1, rel.ID, releaseLabel(rel), mc.Source, fit)
	}
}

func trackRef(t mb.TrackRef) string {
	if t.Track == nil {
		return "-"
	}
	length := "?"
	if ms, ok := t.Track.LengthMS(); ok {
		length = duration(time.Duration(ms) * time.Millisecond)
	}
	return fmt.Sprintf("%d.%02d %q (%s)", t.Disc, t.Track.Position, t.Track.Title, length)
}

func duration(d time.Duration) string {
	d = d.Round(time.Second)
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

// printCopy writes a copying import's proposal.
func printCopy(w io.Writer, c *importer.Candidate, extra []string) {
	p := c.Copy
	m := p.Desired.Meta
	year := ""
	if m.Year != 0 {
		year = fmt.Sprintf(" (%d)", m.Year)
	}
	source := "as-is"
	if c.Choice.Matched() {
		source = "mb:" + c.Choice.Release.ID
	}
	fmt.Fprintf(w, "== %s\n   %s%s, %s, %s\n", c.Source, dash(m.Album), year, dash(m.AlbumArtist), source)
	for _, line := range extra {
		fmt.Fprintf(w, "  %s\n", line)
	}
	var changes []trackChanges
	for _, t := range p.Tracks {
		rel, _ := filepath.Rel(c.Source, t.Src)
		fmt.Fprintf(w, "  copy      %s\n            -> %s\n", rel, dash(t.To))
		changes = append(changes, trackChanges{Name: rel, Changes: t.Changes})
	}
	printTagChanges(w, "tags", changes, len(p.Tracks), p.Measure)
	if p.Measure {
		fmt.Fprintf(w, "  measure   ReplayGain for %d track(s), on the copies\n", len(p.Tracks))
	}
	if p.Cover != nil {
		fmt.Fprintf(w, "  cover     %s -> %s\n", p.Cover.Name, p.Cover.To)
	}
	for _, s := range p.Sidecars {
		fmt.Fprintf(w, "  %-9s %s -> %s\n", s.Kind, s.Name, s.To)
	}
	for _, n := range p.Notes {
		fmt.Fprintf(w, "  note      %s\n", n)
	}
	for _, b := range p.Blockers {
		fmt.Fprintf(w, "  blocked   %s\n", b)
	}
}
