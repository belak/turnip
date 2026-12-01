package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tag"
)

type tagOpts struct {
	release string
	local   bool
	refresh bool
	keep    string
	dryRun  bool
}

func (o tagOpts) request() (tag.Request, error) {
	var req tag.Request
	if o.release != "" && o.local {
		return req, usageErr(errors.New("--release and --local are mutually exclusive"))
	}
	if o.release != "" {
		if !mb.IsMBID(o.release) {
			return req, usageErr(fmt.Errorf("--release: %q is not a MusicBrainz release ID", o.release))
		}
		req.Release = o.release
	}
	req.Local = o.local
	for _, f := range strings.Split(o.keep, ",") {
		if f = strings.TrimSpace(f); f != "" {
			req.Keep = append(req.Keep, f)
		}
	}
	return req, nil
}

func (o *tagOpts) flags(fs *ff.FlagSet, keep bool) {
	fs.StringVar(&o.release, 0, "release", "", "tag against this MusicBrainz release `ID`")
	fs.BoolVar(&o.local, 0, "local", "tag without a release: turnip.toml holds every value")
	fs.BoolVar(&o.refresh, 0, "refresh", "fetch the release again and show what MusicBrainz changed")
	if keep {
		fs.StringVar(&o.keep, 0, "keep", "", "seed `FIELDS` (comma-separated) as overrides from the current tags")
	}
	fs.BoolVar(&o.dryRun, 'n', "dry-run", "show the change screen and stop; exit 3 when there are changes")
}

func (a *app) tagCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("tag").SetParent(parent)
	var o tagOpts
	o.flags(flags, true)
	return &ff.Command{
		Name:      "tag",
		Usage:     "turnip tag [--release ID] [--local] [--refresh] [--keep FIELDS] [-n] DIR",
		ShortHelp: "make an album's tags match its release and turnip.toml",
		LongHelp: "DIR is an album directory, or a file in one. The release is\n" +
			"--release, else mb_release in turnip.toml, else the MUSICBRAINZ_ALBUMID\n" +
			"every file has, else asked for. Each file's text tags become its\n" +
			"effective fields: its own [track] value in turnip.toml, else the\n" +
			"[album] value, else MusicBrainz's. Tags outside tags.fields are\n" +
			"removed; ReplayGain tags and pictures are left alone.\n\n" +
			"The change screen waits for approval: [a] apply, [e] edit the\n" +
			"proposed turnip.toml, [q] quit, [v] show all.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("tag needs one DIR"))
			}
			return a.tag(ctx, args[0], o)
		},
	}
}

func (a *app) tag(ctx context.Context, arg string, o tagOpts) error {
	req, err := o.request()
	if err != nil {
		return err
	}
	s, err := a.open(ctx, arg)
	if err != nil {
		return err
	}
	tp, ok, err := a.newTagPlanner(ctx, s, req, o.refresh)
	if err != nil || !ok {
		return err
	}
	return a.reviewTag(ctx, tp, o.dryRun)
}

// reviewTag shows a tag plan and applies it once approved.
func (a *app) reviewTag(ctx context.Context, tp *tagPlanner, dryRun bool) error {
	p := tp.plan
	if !p.Changes() && len(p.Errors) == 0 {
		if !dryRun {
			if err := tp.executor().WriteCache(p); err != nil {
				return failureErr(err)
			}
		}
		fmt.Fprintf(a.stdout, "%s: up to date\n", p.Dir)
		return nil
	}
	loop := &reviewLoop{
		screen:    func() *review.Album { return &tp.plan.Screen },
		changes:   func() bool { return tp.plan.Changes() },
		hasErrors: func() bool { return len(tp.plan.Errors) > 0 },
		proposed:  func() []byte { return tp.plan.Proposed },
		replan:    tp.replan,
		apply: func(ctx context.Context) error {
			ex := tp.executor()
			if err := ex.Apply(ctx, tp.plan); err != nil {
				return err
			}
			a.applied(tp.plan.Dir, tp.plan.Intent != nil, ex.Backup, ex.Writer.Done)
			return nil
		},
	}
	return a.runReview(ctx, loop, dryRun)
}

func (a *app) applied(dir string, intentWritten bool, backup string, files int) {
	var parts []string
	if intentWritten {
		parts = append(parts, intent.FileName+" written")
	}
	if backup != "" {
		parts = append(parts, "old "+intent.FileName+" saved to "+backup)
	}
	parts = append(parts, plural(files, "file", "files")+" written")
	fmt.Fprintf(a.stdout, "%s: %s\n", dir, strings.Join(parts, ", "))
}

// tagPlanner plans one album's tags and plans again after an edit.
type tagPlanner struct {
	s       *session
	refresh bool
	now     func() time.Time
	in      tag.Input
	plan    *tag.Plan
}

// newTagPlanner chooses the target, asking on a terminal when nothing
// names it, and makes the first plan. It reports false when the user
// skipped the album.
func (a *app) newTagPlanner(ctx context.Context, s *session, req tag.Request, refresh bool) (*tagPlanner, bool, error) {
	target, ok := tag.Choose(req, s.cur, s.album)
	if !ok {
		if !a.tty {
			return nil, false, usageErr(fmt.Errorf("%s: no release; pass --release ID or --local, or run on a terminal to search", s.album.Dir))
		}
		if target, ok = a.chooseRelease(ctx, s); !ok {
			fmt.Fprintf(a.stdout, "%s: skipped\n", s.album.Dir)
			return nil, false, nil
		}
	}
	tp := &tagPlanner{s: s, refresh: refresh, now: a.now}
	tp.in = tag.Input{Album: s.album, Disk: s.disk, Text: s.disk, Fields: s.cfg.Tags.Fields, Keep: req.Keep}
	if s.cur != nil {
		tp.in.Was, tp.in.HasWas = s.cur.Release, true
	}
	if err := tp.make(ctx, target); err != nil {
		return nil, false, failureErr(err)
	}
	return tp, true, nil
}

// make plans against target, fetching the releases it needs.
func (tp *tagPlanner) make(ctx context.Context, target tag.Target) error {
	in := tp.in
	in.Target, in.Release, in.Raw, in.Refresh, in.Prior = target, nil, nil, false, nil
	if !target.Local {
		r, refreshed, err := tp.s.release(ctx, target.Release, tp.refresh)
		if err != nil {
			return err
		}
		in.Release, in.Refresh = r.Release, refreshed
		if r.Fetched {
			in.Raw = r.Raw
		}
	}
	if in.HasWas && in.Was != "" && in.Was != target.Release {
		r, _, err := tp.s.release(ctx, in.Was, false)
		if err != nil {
			return fmt.Errorf("the album's current release: %w", err)
		}
		in.Prior = r.Release
	}
	p, err := tag.Make(in)
	if err != nil {
		return err
	}
	tp.in, tp.plan = in, p
	return nil
}

// remake plans again with the files' final names, from the releases
// already in hand.
func (tp *tagPlanner) remake(names []string) error {
	in := tp.in
	in.Names = names
	p, err := tag.Make(in)
	if err != nil {
		return err
	}
	tp.in, tp.plan = in, p
	return nil
}

// replan plans from text saved in the editor. Its mb_release picks the
// target, against the release the text was proposed for.
func (tp *tagPlanner) replan(ctx context.Context, text []byte) error {
	cur, err := intent.Parse(text, intentFiles(tp.s.album), tp.s.cfg.Tags.Fields)
	if err != nil {
		return err
	}
	target, _ := tag.Choose(tag.Request{}, cur, tp.s.album)
	prev := tp.plan.Target
	tp.in.Text, tp.in.Keep = text, nil
	tp.in.Was, tp.in.HasWas = prev.Release, true
	if target.Release == prev.Release && target.Local == prev.Local {
		target.Source = prev.Source
	}
	if err := tp.make(ctx, target); err != nil {
		if _, ok := errors.AsType[*intent.Error](err); ok {
			return err
		}
		// Reopen the editor with the problem, such as a release that
		// cannot be fetched.
		return &intent.Error{Problems: []string{err.Error()}}
	}
	return nil
}

func (tp *tagPlanner) executor() *tag.Executor {
	return &tag.Executor{
		Writer: &retag.Writer{FLAC: tp.s.flac}, Cache: tp.s.cache, Backups: tp.s.backups, Now: tp.now,
	}
}

// chooseRelease is the release prompt: search candidates, a pasted ID,
// local, or skip. It reports false to skip.
func (a *app) chooseRelease(ctx context.Context, s *session) (tag.Target, bool) {
	title, artist := tag.Query(s.album)
	fmt.Fprintf(a.stderr, "%s: %s, no release\n", s.album.Dir, plural(len(s.album.Files), "file", "files"))
	var cands []tag.Candidate
	search := func() {
		cands = nil
		if title == "" && artist == "" {
			fmt.Fprintln(a.stderr, "no album or artist in the tags to search for; use / to search")
			return
		}
		results, err := s.mb.SearchReleases(ctx, title, artist)
		if err != nil {
			a.warn("search: %v", err)
			return
		}
		full := map[string]*mb.Release{}
		for _, id := range tag.NeedFull(s.album, results) {
			if r, err := s.releases.Get(ctx, id, false); err == nil {
				full[id] = r.Release
			}
		}
		cands = tag.Candidates(s.album, results, full)
		if len(cands) == 0 {
			fmt.Fprintf(a.stderr, "no releases found for %q by %q\n", title, artist)
		}
		for i, c := range cands {
			fmt.Fprintf(a.stderr, "  [%d] %s\n", i+1, c.Line)
		}
	}
	search()
	for {
		keys := "[/] search  paste a release ID  [l] local  [s] skip:"
		if len(cands) > 0 {
			keys = fmt.Sprintf("[1-%d] pick  ", len(cands)) + keys
		}
		answer, ok := a.prompt(keys)
		if !ok {
			return tag.Target{}, false
		}
		switch strings.ToLower(answer) {
		case "":
			continue
		case "s":
			return tag.Target{}, false
		case "l":
			return tag.Target{Local: true, Source: tag.FromPrompt}, true
		case "/":
			if t, ok := a.prompt(fmt.Sprintf("album [%s]:", title)); ok && t != "" {
				title = t
			}
			if t, ok := a.prompt(fmt.Sprintf("artist [%s]:", artist)); ok && t != "" {
				artist = t
			}
			search()
			continue
		}
		if n := pick(answer, len(cands)); n > 0 {
			return tag.Target{Release: cands[n-1].Release.ID, Source: tag.FromPrompt}, true
		}
		if !mb.IsMBID(answer) {
			a.warn("%q is not a MusicBrainz release ID", answer)
			continue
		}
		return tag.Target{Release: answer, Source: tag.FromPrompt}, true
	}
}

// pick reads a candidate number, or 0.
func pick(s string, n int) int {
	if len(s) != 1 || s[0] < '1' || s[0] > '9' {
		return 0
	}
	if i := int(s[0] - '0'); i <= n {
		return i
	}
	return 0
}
