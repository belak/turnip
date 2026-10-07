package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/apply"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/query"
)

func (a *app) refreshCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("refresh").SetParent(parent)
	var m modeFlags
	m.register(flags)
	noCache := flags.Bool(0, "no-cache", "refetch every release instead of using cached responses")
	return &ff.Command{
		Name:      "refresh",
		Usage:     "turnip refresh [--dry-run | --apply] [--no-cache] [QUERY]",
		ShortHelp: "fetch current MusicBrainz data for linked releases, review, apply",
		LongHelp: "Fetches each selected album's release, album by album at the\n" +
			"MusicBrainz rate limit, reusing cached responses younger than\n" +
			"musicbrainz.refresh_cache_hours unless --no-cache is given. Albums\n" +
			"whose release did not change anything print nothing. For the rest it\n" +
			"shows the upstream changes to unpinned fields, offers to unpin pins\n" +
			"upstream now matches (default No), and shows the tag and path\n" +
			"changes, then asks Apply / Skip. Apply accepts the fetched release and\n" +
			"the unpins, then writes the files; Skip keeps the old release. A\n" +
			"release whose track list changed is skipped: it needs a rematch.\n" +
			"--apply applies without asking and never unpins.\n\n" + query.Help,
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 1 {
				return usageErr(errors.New("refresh takes at most one QUERY; quote it"))
			}
			md, err := a.resolve(m)
			if err != nil {
				return err
			}
			src := ""
			if len(args) == 1 {
				src = args[0]
			}
			return a.refresh(ctx, md, src, *noCache)
		},
	}
}

type refreshRun struct {
	app *app
	s   *session
	md  mode

	linked, unchanged, proposed, applied, skipped, blocked, failed int
	interrupted                                                    bool
}

// upstreamChange is one unpinned field that a fetched release changes.
type upstreamChange struct {
	name     string
	old, new string
}

// unpinOffer is a pin the fetched release now agrees with.
type unpinOffer struct {
	name string
	pin  dbq.Pin
}

func (a *app) refresh(ctx context.Context, md mode, src string, noCache bool) error {
	var q *query.Query
	if src != "" {
		var err error
		if q, err = query.Compile(src); err != nil {
			return usageErr(err)
		}
	}
	s, err := a.openWriter(ctx, writerOpts{configGate: true, writesMaster: true})
	if err != nil {
		return err
	}
	defer s.Close()

	all, err := catalog.Load(ctx, s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	selected, err := selectAlbums(s.policy, all, q)
	if err != nil {
		return usageErr(err)
	}
	client := a.musicBrainz(s, noCache)
	maxAge := time.Duration(s.cfg.MB.RefreshCacheHours) * time.Hour
	planner := &apply.Planner{Root: s.master, Policy: s.policy}
	ex := &apply.Executor{Root: s.master, DB: s.db}
	r := &refreshRun{app: a, s: s, md: md}

	for _, sel := range selected {
		if sel.Release == nil {
			continue
		}
		if ctx.Err() != nil {
			r.interrupted = true
			break
		}
		// Earlier albums may have accepted intent, even where their
		// writes then failed, so each album is planned against the
		// catalog as it now is.
		if all, err = catalog.Load(context.WithoutCancel(ctx), s.db.Q); err != nil {
			return failureErr(err)
		}
		al := byID(all, sel.Row.ID)
		if al == nil || al.Release == nil {
			continue
		}
		r.linked++
		fmt.Fprintf(a.stderr, "turnip: fetching %s (%d)\n", al.Dir(), r.linked)
		rel, resp, err := client.Release(ctx, al.Release.ID, maxAge)
		if err != nil {
			if ctx.Err() != nil {
				r.interrupted = true
				break
			}
			a.warn("%s: %v", al.Dir(), err)
			r.failed++
			continue
		}
		if err := r.album(ctx, planner, ex, all, al, rel, resp); err != nil {
			return err
		}
		if r.interrupted {
			break
		}
	}
	if ctx.Err() != nil {
		r.interrupted = true
	}
	return r.finish(ex)
}

func (r *refreshRun) album(ctx context.Context, planner *apply.Planner, ex *apply.Executor, all []*catalog.Album,
	al *catalog.Album, rel *mb.Release, resp mb.Response,
) error {
	a, s := r.app, r.s
	if rel.ID != al.Release.ID || !slices.Equal(rel.TrackList(), al.Release.TrackList()) {
		fmt.Fprintf(a.stdout, "== %s\n  skipped: release changed; needs rematch (forget it, then import it again with --release)\n\n", al.Dir())
		r.blocked++
		return nil
	}

	fresh := *al
	fresh.Release = rel
	changes, offers := upstreamDiff(s.policy, al, &fresh)
	if len(changes) == 0 && len(offers) == 0 {
		r.unchanged++
		return nil
	}
	r.proposed++

	plan := r.plan(ctx, planner, all, &fresh)
	if err := apply.RecordObservations(ctx, s.db.Q, plan); err != nil {
		return failureErr(err)
	}
	var lines []string
	for _, c := range changes {
		lines = append(lines, fmt.Sprintf("upstream  %s: %s -> %s", c.name, quoted(c.old), quoted(c.new)))
	}
	for _, o := range offers {
		lines = append(lines, fmt.Sprintf("agrees    %s: upstream now matches the pinned value %s", o.name, quoted(o.pin.Value)))
	}
	printPlanWith(a.stdout, plan, false, lines)

	var unpins []dbq.Pin
	if r.md == interactive {
		for _, o := range offers {
			if a.confirm(fmt.Sprintf("%s: unpin %s, now that upstream matches?", al.Dir(), o.name)) {
				unpins = append(unpins, o.pin)
			}
			if ctx.Err() != nil {
				r.interrupted = true
				return nil
			}
		}
		if len(unpins) > 0 {
			unpinned := fresh
			unpinned.Pins = slices.DeleteFunc(slices.Clone(fresh.Pins), func(p dbq.Pin) bool {
				return slices.ContainsFunc(unpins, func(u dbq.Pin) bool { return u.Field == p.Field && u.TrackID == p.TrackID })
			})
			plan = r.plan(ctx, planner, all, &unpinned)
			fmt.Fprintln(a.stdout, "after those choices:")
			printPlan(a.stdout, plan, false)
		}
	}
	fmt.Fprintln(a.stdout)
	if len(plan.Blockers) > 0 {
		fmt.Fprintf(a.stdout, "  skipped: blocked; the old release stays accepted\n\n")
		r.blocked++
		return nil
	}
	plan.Unpins = unpins
	plan, ok, err := a.resolveConflicts(ctx, r.md, planner, plan, "run turnip refresh interactively")
	if err != nil {
		return err
	}
	if !ok {
		r.skipped++
		return nil
	}
	// Conflict choices can move the album.
	if r.collides(plan, all) {
		return nil
	}
	plan.Release = &apply.ReleaseUpdate{MBID: rel.ID, Data: resp.Body, FetchedAt: resp.FetchedAt}

	switch r.md {
	case dryRun:
		return nil
	case interactive:
		answer := a.ask(al.Dir()+":", []choice{{"a", "apply"}, {"s", "skip"}}, "s")
		if ctx.Err() != nil {
			r.interrupted = true
			return nil
		}
		if answer != "a" {
			fmt.Fprintf(a.stdout, "skipped %s; the old release stays accepted\n\n", al.Dir())
			r.skipped++
			return nil
		}
	}

	current, err := catalog.Load(context.WithoutCancel(ctx), s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	if r.collides(plan, current) {
		return nil
	}
	if err := ex.Recheck(ctx, plan); err != nil {
		a.warn("%s: %v; the old release stays accepted", al.Dir(), err)
		r.failed++
		return nil
	}
	if plan.HasWork() {
		fmt.Fprintf(a.stderr, "turnip: applying %s\n", al.Dir())
	}
	err = ex.Apply(ctx, plan)
	switch {
	case errors.Is(err, apply.ErrInterrupted):
		r.interrupted = true
		return nil
	case err != nil:
		a.warn("%s: %v", al.Dir(), err)
		r.failed++
		return nil
	}
	r.applied++
	return nil
}

// plan plans an album against the desired directories of every other
// catalogued album.
func (r *refreshRun) plan(ctx context.Context, planner *apply.Planner, all []*catalog.Album, al *catalog.Album) *apply.Plan {
	p := planner.Plan(ctx, al, nil)
	apply.CheckCollisions([]*apply.Plan{p}, r.others(all, al.Row.ID))
	return p
}

// others maps the folded desired directory of every catalogued album but
// one to where it is.
func (r *refreshRun) others(all []*catalog.Album, except int64) map[string]string {
	out := map[string]string{}
	for _, o := range all {
		if o.Row.ID == except {
			continue
		}
		if d := r.s.policy.Desired(o); d.Paths.Dir != "" {
			out[paths.Fold(d.Paths.Dir)] = o.Dir()
		}
	}
	return out
}

// collides checks a final plan's directory against the catalog again and
// reports, as a skip, a collision found.
func (r *refreshRun) collides(p *apply.Plan, all []*catalog.Album) bool {
	before := len(p.Blockers)
	apply.CheckCollisions([]*apply.Plan{p}, r.others(all, p.Album.Row.ID))
	if len(p.Blockers) == before {
		return false
	}
	for _, b := range p.Blockers[before:] {
		fmt.Fprintf(r.app.stdout, "  blocked   %s\n", b)
	}
	fmt.Fprintf(r.app.stdout, "  skipped: blocked; the old release stays accepted\n\n")
	r.blocked++
	return true
}

func byID(all []*catalog.Album, id int64) *catalog.Album {
	for _, a := range all {
		if a.Row.ID == id {
			return a
		}
	}
	return nil
}

func (r *refreshRun) finish(ex *apply.Executor) error {
	a := r.app
	if r.linked == 0 && !r.interrupted {
		fmt.Fprintln(a.stdout, "no changes (no albums linked to MusicBrainz)")
		return nil
	}
	if r.proposed == 0 && r.skipped == 0 && r.blocked == 0 && r.failed == 0 && !r.interrupted {
		fmt.Fprintf(a.stdout, "no changes (%d linked album(s) unchanged)\n", r.unchanged)
		return nil
	}
	fmt.Fprintf(a.stdout, "%d linked album(s): %d unchanged, %d changed, %d applied, %d skipped, %d blocked, %d failed; %d file operations\n",
		r.linked, r.unchanged, r.proposed, r.applied, r.skipped, r.blocked, r.failed, ex.Done)
	if r.interrupted {
		a.warn("interrupted; the remaining albums were not refreshed")
	}
	if r.interrupted || r.failed > 0 || r.blocked > 0 || (r.skipped > 0 && r.md != interactive) {
		return failureErr(errPartial)
	}
	if r.md == dryRun && r.skipped > 0 {
		return failureErr(errPartial)
	}
	return nil
}

// upstreamDiff compares the metadata of the accepted and fetched
// releases before pins. It returns the unpinned fields that change, and
// the pins the fetched release now agrees with where the accepted one did
// not.
func upstreamDiff(pol catalog.Policy, old, fresh *catalog.Album) ([]upstreamChange, []unpinOffer) {
	before, after := pol.Upstream(old), pol.Upstream(fresh)
	albumPins := map[string]dbq.Pin{}
	trackPins := map[int64]map[string]dbq.Pin{}
	for _, p := range old.Pins {
		if !p.TrackID.Valid {
			albumPins[p.Field] = p
			continue
		}
		if trackPins[p.TrackID.Int64] == nil {
			trackPins[p.TrackID.Int64] = map[string]dbq.Pin{}
		}
		trackPins[p.TrackID.Int64][p.Field] = p
	}

	var changes []upstreamChange
	var offers []unpinOffer
	compare := func(name string, f meta.Field, o, n string, pins map[string]dbq.Pin) {
		pin, pinned := pins[f.Name]
		switch {
		case pinned && n == pin.Value && o != pin.Value:
			offers = append(offers, unpinOffer{name: name, pin: pin})
		case !pinned && o != n:
			changes = append(changes, upstreamChange{name: name, old: o, new: n})
		}
	}
	for _, f := range meta.ScopeFields(meta.AlbumScope) {
		if f.Type == meta.Image {
			continue
		}
		compare(f.Name, f, before.Value(f.Name), after.Value(f.Name), albumPins)
	}
	for i, t := range old.Tracks {
		pins := trackPins[t.Row.ID]
		if pins == nil {
			pins = map[string]dbq.Pin{}
		}
		for _, f := range meta.ScopeFields(meta.TrackScope) {
			if f.Type == meta.Analysis {
				continue
			}
			compare(trackLabel(before, before.Tracks[i])+" "+f.Name, f, before.Tracks[i].Value(f.Name), after.Tracks[i].Value(f.Name), pins)
		}
	}
	return changes, offers
}
