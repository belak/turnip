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
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tag"
)

type tagOpts struct {
	release   string
	local     bool
	refresh   bool
	keep      string
	writeTOML bool
	approval
}

func (o tagOpts) request() (tag.Request, error) {
	var req tag.Request
	if o.release != "" && o.local {
		return req, usageErr(errors.New("--release and --local are mutually exclusive"))
	}
	if o.release != "" {
		id, group, ok := mb.ParseRelease(o.release)
		switch {
		case !ok:
			return req, usageErr(fmt.Errorf("--release: %q is not a MusicBrainz release ID or URL", o.release))
		case group:
			return req, usageErr(fmt.Errorf("--release: %s is a release group; pass one of its releases, or leave out --release and paste it at the prompt to pick one", id))
		}
		req.Release = id
	}
	req.Local = o.local
	for _, f := range strings.Split(o.keep, ",") {
		if f = strings.TrimSpace(f); f != "" {
			req.Keep = append(req.Keep, f)
		}
	}
	return req, nil
}

func (o *tagOpts) flags(fs *ff.FlagSet) {
	fs.StringVar(&o.release, 0, "release", "", "tag against this MusicBrainz release: its `ID` or musicbrainz.org URL")
	fs.BoolVar(&o.local, 0, "local", "tag without a release: turnip.toml holds every value")
	fs.BoolVar(&o.refresh, 0, "refresh", "fetch the release again and show what MusicBrainz changed")
	o.approvalFlags(fs)
}

// keepFlag adds --keep, which fix does not take.
func (o *tagOpts) keepFlag(fs *ff.FlagSet) {
	fs.StringVar(&o.keep, 0, "keep", "", "seed `FIELDS` (comma-separated) as overrides from the current tags")
}

// writeTOMLFlag adds --write-toml, which only tag takes.
func (o *tagOpts) writeTOMLFlag(fs *ff.FlagSet) {
	fs.BoolVar(&o.writeTOML, 0, "write-toml", "only write a new turnip.toml, without asking; -n prints it")
}

func (a *app) tagCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("tag").SetParent(parent)
	var o tagOpts
	o.flags(flags)
	o.keepFlag(flags)
	o.writeTOMLFlag(flags)
	return &ff.Command{
		Name:      "tag",
		Usage:     "turnip tag [FLAGS] DIR",
		ShortHelp: "choose an album's release and make its tags match",
		LongHelp: "Chooses an album's release and makes its tags match it, plus the\n" +
			"overrides in turnip.toml. The release is --release, else the one\n" +
			"turnip.toml or the tags name, else a MusicBrainz search. --local tags\n" +
			"without a release: turnip.toml holds every value.\n" +
			"\n" +
			"Each tag comes from the track's table in turnip.toml, else [album],\n" +
			"else MusicBrainz. Tags outside tags.fields are removed; ReplayGain\n" +
			"tags and pictures are left alone. An album without a turnip.toml\n" +
			"gets one, naming its release; after that it changes only when you\n" +
			"save it from the editor.",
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
	if o.writeTOML {
		return a.initIntent(ctx, s, req, o)
	}
	tp, err := a.newTagPlanner(ctx, s, req, o.refresh)
	if err != nil {
		return err
	}
	return a.runReview(ctx, &reviewLoop{
		plan:      func() (*review.Album, bool) { return &tp.plan.Screen, tp.plan.Changes() },
		proposed:  func() []byte { return tp.plan.Proposed },
		hints:     func() []intent.RefTable { return tp.plan.Hints },
		current:   func() []byte { return tp.plan.Current },
		replan:    tp.replan,
		choose:    func(ctx context.Context) error { return a.chooseAgain(ctx, tp) },
		canChoose: tp.canChoose,
		apply: func(ctx context.Context) error {
			var n int
			err := a.withProgress(func(p *progress) (err error) {
				n, err = (&tag.Executor{Writer: a.writer(s, p)}).Apply(ctx, tp.plan)
				return err
			})
			if err != nil {
				return err
			}
			a.applied(tp.plan.Dir, tp.plan.Intent != nil, n)
			return nil
		},
	}, o.approval)
}

// initIntent writes the turnip.toml tag would create, without the
// change screen or any tag writes. It never prompts for the release. Plan
// errors are warned about: the file is where to fix them.
func (a *app) initIntent(ctx context.Context, s *session, req tag.Request, o tagOpts) error {
	if s.cur != nil {
		return usageErr(fmt.Errorf("%s: already has %s", s.album.Dir, intent.FileName))
	}
	if _, _, ok := tag.Choose(req, nil, s.album); !ok {
		return usageErr(fmt.Errorf("%s: no release in the tags; pass --release ID or --local", s.album.Dir))
	}
	tp, err := a.newTagPlanner(ctx, s, req, o.refresh)
	if err != nil {
		return err
	}
	for _, e := range tp.plan.Errors {
		a.warn("%s", e)
	}
	if o.dryRun {
		_, err := a.stdout.Write(tp.plan.Proposed)
		return err
	}
	if err := intent.Write(s.album.Dir, tp.plan.Proposed); err != nil {
		return failureErr(err)
	}
	fmt.Fprintf(a.stdout, "%s: %s written\n", s.album.Dir, intent.FileName)
	return nil
}

func (a *app) applied(dir string, intentWritten bool, files int) {
	var parts []string
	if intentWritten {
		parts = append(parts, intent.FileName+" written")
	}
	parts = append(parts, plural(files, "file", "files")+" written")
	fmt.Fprintf(a.stdout, "%s: %s\n", dir, strings.Join(parts, ", "))
}

// tagPlanner plans one album's tags and plans again after an edit or
// another release choice.
type tagPlanner struct {
	s       *session
	refresh bool
	in      tag.Input
	plan    *tag.Plan
	// search is the release prompt's, kept to show its results again.
	search releaseSearch
}

// newTagPlanner chooses the target, asking on a terminal when nothing
// names it, and makes the first plan. It returns errSkipped when the user
// skipped the album.
func (a *app) newTagPlanner(ctx context.Context, s *session, req tag.Request, refresh bool) (*tagPlanner, error) {
	tp := &tagPlanner{s: s, refresh: refresh}
	r, err := paths.New(s.cfg.Paths)
	if err != nil {
		return nil, usageErr(err)
	}
	target, from, ok := tag.Choose(req, s.cur, s.album)
	if !ok {
		if !a.tty {
			return nil, usageErr(fmt.Errorf("%s: no release; pass --release ID or --local, or run on a terminal to search", s.album.Dir))
		}
		fmt.Fprintf(a.stderr, "%s: %s, no release\n", s.album.Dir, plural(len(s.album.Files), "file", "files"))
		if target, ok = a.chooseRelease(ctx, s, &tp.search, "skip"); !ok {
			fmt.Fprintf(a.stdout, "%s: skipped\n", s.album.Dir)
			return nil, errSkipped
		}
		from = tag.FromPrompt
	}
	// Refuse before fetching the release; tag.Make checks these too.
	if err := tag.Settled(target, req.Keep, s.cur); err != nil {
		return nil, usageErr(err)
	}
	if err := tag.CheckKeep(req.Keep, s.cfg.Tags.Fields); err != nil {
		return nil, usageErr(err)
	}
	for {
		in := tag.Input{Album: s.album, Disk: s.cur, Cur: s.cur, Target: target, From: from, Fields: s.cfg.Tags.Fields,
			Keep: req.Keep, FeaturedArtists: s.cfg.Tags.FeaturedArtists,
			Tolerance: time.Duration(s.cfg.MB.DurationTolerance), Paths: r}
		err := tp.make(ctx, in)
		if err == nil {
			return tp, nil
		}
		// A release chosen at the prompt that cannot be planned, such as
		// a pasted ID that is not a release's, asks again.
		if from != tag.FromPrompt || ctx.Err() != nil {
			if _, ok := errors.AsType[*tag.RequestError](err); ok {
				return nil, usageErr(err)
			}
			return nil, failureErr(err)
		}
		a.warn("%v", err)
		a.groupReleases(ctx, s, &tp.search, target, err)
		if target, ok = a.chooseRelease(ctx, s, &tp.search, "skip"); !ok {
			fmt.Fprintf(a.stdout, "%s: skipped\n", s.album.Dir)
			return nil, errSkipped
		}
	}
}

// make plans from in, loading the release its target names. On an error
// the planner keeps its last plan.
func (tp *tagPlanner) make(ctx context.Context, in tag.Input) error {
	in.Refresh = tp.refresh
	in, err := tag.Load(ctx, tp.s.releases, in)
	if err != nil {
		return err
	}
	p, err := tag.Make(in)
	if err != nil {
		return err
	}
	tp.in, tp.plan = in, p
	return nil
}

// replan plans from text saved in the editor. Its mb_release picks the
// target.
func (tp *tagPlanner) replan(ctx context.Context, text []byte) error {
	cur, err := intent.Parse(text, intent.Files(tp.s.album), tp.s.cfg.Tags.Fields)
	if ie, ok := errors.AsType[*intent.Error](err); ok {
		return editProblems(ie.Problems)
	}
	if err != nil {
		return err
	}
	in := tp.in
	in.Cur, in.Keep = cur, nil
	in.Target, in.From, _ = tag.Choose(tag.Request{}, cur, tp.s.album)
	if err := tp.make(ctx, in); err != nil {
		if ie, ok := errors.AsType[*intent.Error](err); ok {
			return editProblems(ie.Problems)
		}
		// Reopen the editor with the problem, such as a release that
		// cannot be fetched.
		return editProblems{err.Error()}
	}
	return nil
}

// canChoose reports whether the release can be chosen again: only while
// the album has no turnip.toml, on disk or edited. After that its
// mb_release names the release.
func (tp *tagPlanner) canChoose() bool { return tp.in.Cur == nil }

// chooseAgain reopens the release prompt from the change screen, with the
// results of the last search, and plans against what is picked. Backing
// out keeps the plan; a release that cannot be planned reopens the
// prompt.
func (a *app) chooseAgain(ctx context.Context, tp *tagPlanner) error {
	for {
		target, ok := a.chooseRelease(ctx, tp.s, &tp.search, "back")
		if !ok {
			return ctx.Err()
		}
		in := tp.in
		in.Target, in.From = target, tag.FromPrompt
		err := tp.make(ctx, in)
		if err == nil || ctx.Err() != nil {
			return err
		}
		a.warn("%v", err)
		a.groupReleases(ctx, tp.s, &tp.search, target, err)
	}
}

// groupReleases answers a chosen ID MusicBrainz has no release for: when
// it is a release group's, its releases become the prompt's candidates.
func (a *app) groupReleases(ctx context.Context, s *session, rs *releaseSearch, target tag.Target, err error) {
	if target.Release == "" || !errors.Is(err, mb.ErrNotFound) {
		return
	}
	a.listGroup(ctx, s, rs, target.Release)
}

// listGroup makes a release group's releases the prompt's candidates,
// and reports whether it has any.
func (a *app) listGroup(ctx context.Context, s *session, rs *releaseSearch, id string) bool {
	results, err := s.mb.GroupReleases(ctx, id)
	if err != nil {
		a.warn("search: %v", err)
		return false
	}
	if len(results) == 0 {
		return false
	}
	rs.cands, rs.done = a.candidates(ctx, s, results), true
	fmt.Fprintf(a.stderr, "%s is a release group; its releases:\n", id)
	return true
}

// candidates ranks search results against the album.
func (a *app) candidates(ctx context.Context, s *session, results []mb.Release) []tag.Candidate {
	full := map[string]*mb.Release{}
	for _, id := range tag.NeedFull(s.album, results) {
		if r, err := s.releases.Get(ctx, id, false); err == nil {
			full[id] = r.Release
		}
	}
	return tag.Candidates(s.album, results, full, time.Duration(s.cfg.MB.DurationTolerance))
}

// releaseSearch is the release prompt's query and the candidates it last
// found.
type releaseSearch struct {
	title, artist string
	cands         []tag.Candidate
	// done is set once the query has been run.
	done bool
}

// chooseRelease is the release prompt: search candidates, a pasted ID,
// local, or s, labelled back. It shows the search's last results, and
// searches first when it has none. It reports false for s.
func (a *app) chooseRelease(ctx context.Context, s *session, rs *releaseSearch, back string) (tag.Target, bool) {
	search := func() {
		rs.cands, rs.done = nil, true
		if rs.title == "" && rs.artist == "" {
			fmt.Fprintln(a.stderr, "no album or artist in the tags to search for; use / to search")
			return
		}
		results, err := s.mb.SearchReleases(ctx, rs.title, rs.artist)
		if err != nil {
			a.warn("search: %v", err)
			return
		}
		rs.cands = a.candidates(ctx, s, results)
		if len(rs.cands) == 0 {
			fmt.Fprintf(a.stderr, "no releases found for %q by %q\n", rs.title, rs.artist)
		}
	}
	show := func() {
		for i, c := range rs.cands {
			fmt.Fprintf(a.stderr, "  [%d] %s\n", i+1, c.Line)
		}
	}
	if !rs.done {
		rs.title, rs.artist = tag.Query(s.album)
		search()
	}
	show()
	for {
		keys := "[/] search  paste an ID or URL  [l] local  [s] " + back + ":"
		switch n := len(rs.cands); {
		case n == 1:
			keys = "[1] pick  " + keys
		case n > 1:
			keys = fmt.Sprintf("[1-%d] pick  ", n) + keys
		}
		answer, ok := a.prompt(ctx, keys)
		if !ok {
			return tag.Target{}, false
		}
		switch strings.ToLower(answer) {
		case "":
			continue
		case "s":
			return tag.Target{}, false
		case "l":
			return tag.Target{Local: true}, true
		case "/":
			if t, ok := a.prompt(ctx, fmt.Sprintf("album [%s]:", rs.title)); ok && t != "" {
				rs.title = t
			}
			if t, ok := a.prompt(ctx, fmt.Sprintf("artist [%s]:", rs.artist)); ok && t != "" {
				rs.artist = t
			}
			search()
			show()
			continue
		}
		if n := pick(answer, len(rs.cands)); n > 0 {
			return tag.Target{Release: rs.cands[n-1].Release.ID}, true
		}
		id, group, ok := mb.ParseRelease(answer)
		switch {
		case !ok:
			a.warn("%q is not a MusicBrainz release ID or URL", answer)
			continue
		case group:
			if !a.listGroup(ctx, s, rs, id) {
				a.warn("release group %s has no releases on MusicBrainz", id)
			}
			show()
			continue
		}
		return tag.Target{Release: id}, true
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
