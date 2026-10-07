package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/apply"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/query"
)

func (a *app) reconcileCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("reconcile").SetParent(parent)
	var m modeFlags
	m.register(flags)
	return &ff.Command{
		Name:      "reconcile",
		Usage:     "turnip reconcile [--dry-run | --apply] [QUERY]",
		ShortHelp: "make master files match desired state",
		LongHelp: "Compares each selected album's files with desired state and proposes\n" +
			"retags, renames, art changes, and ReplayGain measurement. Outside edits\n" +
			"are conflicts: pin the file's value, overwrite it, or skip the album;\n" +
			"--apply skips them. Also finishes work an interrupted command left.\n" +
			"An unscoped reconcile that completes without skips records the config\n" +
			"as reconciled, which clears the config gate.\n\n" + query.Help,
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 1 {
				return usageErr(errors.New("reconcile takes at most one QUERY; quote it"))
			}
			md, err := a.resolve(m)
			if err != nil {
				return err
			}
			src := ""
			if len(args) == 1 {
				src = args[0]
			}
			return a.reconcile(ctx, md, src)
		},
	}
}

func (a *app) reconcile(ctx context.Context, md mode, src string) error {
	var q *query.Query
	if src != "" {
		var err error
		if q, err = query.Compile(src); err != nil {
			return usageErr(err)
		}
	}
	s, err := a.openWriter(ctx, writerOpts{writesMaster: true})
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

	planner := &apply.Planner{Root: s.master, Policy: s.policy}
	plans := planAll(ctx, planner, all, selected)
	for _, p := range plans {
		if err := apply.RecordObservations(ctx, s.db.Q, p); err != nil {
			return failureErr(err)
		}
	}

	r := &reconcileRun{app: a, s: s, mode: md}
	var work []*apply.Plan
	for _, p := range plans {
		if ctx.Err() != nil {
			r.interrupted = true
			break
		}
		if !p.HasWork() && len(p.Blockers) == 0 {
			if p.NeedsRecord() && md != dryRun {
				work = append(work, p)
			}
			continue
		}
		printPlan(a.stdout, p, false)
		fmt.Fprintln(a.stdout)
		if len(p.Blockers) > 0 {
			r.skipped++
			continue
		}
		p, ok, err := a.resolveConflicts(ctx, md, planner, p, "run turnip reconcile interactively")
		if err != nil {
			return err
		}
		if !ok {
			r.skipped++
			continue
		}
		r.proposed++
		work = append(work, p)
	}

	if r.proposed == 0 && r.skipped == 0 && !r.interrupted {
		fmt.Fprintln(a.stdout, "no changes")
	}
	switch {
	case md == dryRun || r.interrupted:
		work = nil
	case md == interactive && r.proposed > 0:
		if !a.confirm(fmt.Sprintf("Apply changes to %d album(s)?", r.proposed)) {
			fmt.Fprintln(a.stdout, "nothing applied")
			work = recordOnly(work)
			r.declined = true
		}
	}

	ex := &apply.Executor{Root: s.master, DB: s.db}
	for i, p := range work {
		if p.HasWork() {
			fmt.Fprintf(a.stderr, "turnip: applying %s (%d/%d)\n", p.Album.Dir(), i+1, len(work))
		}
		err := ex.Apply(ctx, p)
		if errors.Is(err, apply.ErrInterrupted) {
			r.interrupted = true
			break
		}
		if err != nil {
			a.warn("%s: %v", p.Album.Dir(), err)
			r.failed++
			continue
		}
		if p.HasWork() {
			r.applied++
		}
	}
	return r.finish(ctx, ex, q == nil)
}

// selectAlbums filters the catalog by a query over desired metadata.
func selectAlbums(pol catalog.Policy, all []*catalog.Album, q *query.Query) ([]*catalog.Album, error) {
	if q == nil {
		return all, nil
	}
	var out []*catalog.Album
	for _, a := range all {
		env := queryEnv(pol, a)
		ok, err := q.Match(env)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, a)
		}
	}
	return out, nil
}

func queryEnv(pol catalog.Policy, a *catalog.Album) query.Album {
	m, _ := pol.Meta(a)
	return query.Env(m, query.Facts{
		Matched:    a.Row.Matched == 1,
		Added:      a.Row.AddedAt,
		HasArt:     a.Cover() != nil,
		Path:       a.Dir(),
		TrackPaths: a.TrackPaths(),
	})
}

// planAll plans the selected albums and checks their destinations against
// every catalogued album's.
func planAll(ctx context.Context, pl *apply.Planner, all, selected []*catalog.Album) []*apply.Plan {
	plans := make([]*apply.Plan, 0, len(selected))
	chosen := map[int64]bool{}
	for _, a := range selected {
		chosen[a.Row.ID] = true
		plans = append(plans, pl.Plan(ctx, a, nil))
	}
	others := map[string]string{}
	for _, a := range all {
		if chosen[a.Row.ID] {
			continue
		}
		if d := pl.Policy.Desired(a); d.Paths.Dir != "" {
			others[paths.Fold(d.Paths.Dir)] = a.Dir()
		}
	}
	apply.CheckCollisions(plans, others)
	return plans
}

func recordOnly(work []*apply.Plan) []*apply.Plan {
	var out []*apply.Plan
	for _, p := range work {
		if !p.HasWork() {
			out = append(out, p)
		}
	}
	return out
}

type reconcileRun struct {
	app  *app
	s    *session
	mode mode

	proposed, applied, skipped, failed int
	interrupted, declined              bool
}

// resolveConflicts asks about each outside edit, then replans the album
// with the chosen pins in memory and the reviewed observations of the
// conflicting tracks as their baseline. Nothing is committed here; the
// pins commit only when the album is applied. Outside an interactive run
// the album is skipped, with hint saying how to decide.
func (a *app) resolveConflicts(ctx context.Context, md mode, planner *apply.Planner, p *apply.Plan, hint string) (*apply.Plan, bool, error) {
	conflicts := p.Conflicts()
	if len(conflicts) == 0 {
		return p, true, nil
	}
	if md != interactive {
		reason := "skipped: outside edits need a decision; " + hint
		if md == dryRun {
			reason = "would skip: outside edits need a decision"
		}
		fmt.Fprintf(a.stdout, "  %s\n\n", reason)
		return nil, false, nil
	}

	type pin struct {
		track *catalog.Track
		field meta.Field
		value string
	}
	var pins []pin
	albumPinned := map[string]bool{}
	for _, tp := range conflicts {
		for _, fd := range tp.Conflict {
			choices := []choice{{"o", "overwrite"}, {"s", "skip album"}}
			if fd.Pinnable && (fd.Scope != meta.AlbumScope || !albumPinned[fd.Field]) {
				choices = append([]choice{{"p", "pin file value"}}, choices...)
			}
			q := fmt.Sprintf("%s %s: file %s, desired %s.", tp.From, fd.Tag, values(fd.Observed), values(fd.Desired))
			switch a.ask(q, choices, "s") {
			case "s":
				fmt.Fprintf(a.stdout, "  skipped %s\n\n", p.Album.Dir())
				return nil, false, nil
			case "p":
				f, _ := meta.Lookup(fd.Field)
				pins = append(pins, pin{track: tp.Track, field: f, value: pinValue(f, fd.Observed)})
				if f.Scope == meta.AlbumScope {
					albumPinned[f.Name] = true
				}
			}
		}
	}

	// Pins stay proposed until the album is applied; the replan sees them
	// in memory, with the reviewed observations as the baseline.
	album := *p.Album
	album.Pins = slices.Clone(p.Album.Pins)
	var proposed []dbq.Pin
	for _, pn := range pins {
		pin := dbq.Pin{AlbumID: album.Row.ID, Field: pn.field.Name, Value: pn.value}
		if pn.field.Scope == meta.TrackScope {
			pin.TrackID = sql.NullInt64{Int64: pn.track.Row.ID, Valid: true}
		}
		album.Pins = slices.DeleteFunc(album.Pins, func(old dbq.Pin) bool {
			return old.Field == pin.Field && old.TrackID == pin.TrackID
		})
		album.Pins = append(album.Pins, pin)
		proposed = append(proposed, pin)
	}
	approved := map[int64]apply.TrackObs{}
	for _, tp := range conflicts {
		approved[tp.Track.Row.ID] = tp.Obs
	}
	replanned := planner.Plan(ctx, &album, approved)
	replanned.Pins, replanned.Unpins = mergePins(p.Pins, p.Unpins, proposed)
	fmt.Fprintln(a.stdout, "after those choices:")
	printPlan(a.stdout, replanned, false)
	fmt.Fprintln(a.stdout)
	if len(replanned.Blockers) > 0 || len(replanned.Conflicts()) > 0 {
		return nil, false, nil
	}
	return replanned, true, nil
}

// mergePins adds pins chosen during conflict review to a plan's proposed
// pin changes; a later pin on the same field replaces an earlier pin or
// unpin.
func mergePins(pins, unpins, later []dbq.Pin) ([]dbq.Pin, []dbq.Pin) {
	same := func(p dbq.Pin) func(dbq.Pin) bool {
		return func(old dbq.Pin) bool { return old.Field == p.Field && old.TrackID == p.TrackID }
	}
	pins, unpins = slices.Clone(pins), slices.Clone(unpins)
	for _, p := range later {
		pins = slices.DeleteFunc(pins, same(p))
		unpins = slices.DeleteFunc(unpins, same(p))
		pins = append(pins, p)
	}
	return pins, unpins
}

// pinValue turns a file's tag values into a pin value for the field.
func pinValue(f meta.Field, observed []string) string {
	v := strings.Join(observed, "; ")
	if len(observed) > 0 {
		v = observed[0]
	}
	switch f.Type {
	case meta.Int:
		if n := meta.ParseInt(v); n > 0 {
			return fmt.Sprint(n)
		}
		return ""
	case meta.Bool:
		return fmt.Sprint(meta.ParseBool(v))
	default:
		return v
	}
}

func (r *reconcileRun) finish(ctx context.Context, ex *apply.Executor, unscoped bool) error {
	a := r.app
	if ctx.Err() != nil {
		r.interrupted = true
	}
	ctx = context.WithoutCancel(ctx)
	if r.proposed > 0 || r.skipped > 0 {
		fmt.Fprintf(a.stdout, "%d album(s) to change: %d applied, %d skipped, %d failed; %d file operations\n",
			r.proposed, r.applied, r.skipped, r.failed, ex.Done)
	}
	complete := r.mode != dryRun && !r.declined && !r.interrupted && r.skipped == 0 && r.failed == 0
	if unscoped && complete {
		if err := r.s.db.Q.SetSetting(ctx, dbq.SetSettingParams{Key: db.SettingPolicyHash, Value: catalog.PolicyHash(r.s.cfg)}); err != nil {
			return failureErr(err)
		}
	}
	if r.interrupted {
		a.warn("interrupted; the rest is out of date. Run turnip reconcile to finish")
	}
	if r.interrupted || r.skipped > 0 || r.failed > 0 {
		return failureErr(errPartial)
	}
	return nil
}
