package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/apply"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/editdoc"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/query"
)

func (a *app) editCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("edit").SetParent(parent)
	var m modeFlags
	m.register(flags)
	return &ff.Command{
		Name:      "edit",
		Usage:     "turnip edit [--dry-run | --apply] QUERY",
		ShortHelp: "edit metadata in $EDITOR; changes become pins and are written",
		LongHelp: "Opens the selected albums' desired metadata as a TOML document in\n" +
			"$EDITOR (vi when unset). Changing a value pins it; removing a name\n" +
			"from `pinned` returns the field to its upstream value; adding one pins\n" +
			"the current value; \"\" pins a field empty. Errors reopen the editor.\n" +
			"The resulting tag and path changes are shown with Apply / Edit again /\n" +
			"Discard; --apply applies without asking and skips albums that need a\n" +
			"decision, and --dry-run only shows them. edit always needs a terminal.\n\n" + query.Help,
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("edit needs one QUERY; quote it"))
			}
			if !a.tty {
				return usageErr(errors.New("edit needs a terminal for the editor, even with --dry-run or --apply"))
			}
			md, err := a.resolve(m)
			if err != nil {
				return err
			}
			return a.edit(ctx, md, args[0])
		},
	}
}

// editRun is one edit session.
type editRun struct {
	app *app
	s   *session
	md  mode
	all []*catalog.Album
	// others maps the folded desired directory of every album not being
	// edited to where it is; edited holds the edited albums as catalogued.
	others map[string]string
	edited []*catalog.Album

	applied, skipped, failed int
	interrupted              bool
}

func (a *app) edit(ctx context.Context, md mode, src string) error {
	q, err := query.Compile(src)
	if err != nil {
		return usageErr(err)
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
	if len(selected) == 0 {
		fmt.Fprintln(a.stdout, "no changes (no albums match)")
		return nil
	}

	dir, err := os.MkdirTemp("", "turnip-edit-")
	if err != nil {
		return failureErr(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, "edit.toml")

	r := &editRun{app: a, s: s, md: md, all: all}
	doc := editdoc.Generate(s.policy, selected)
	text := doc.Text
	for {
		saved, err := a.runEditor(ctx, file, text)
		if err != nil {
			return failureErr(err)
		}
		crash.Point(crash.EditorClosed)
		if ctx.Err() != nil {
			a.warn("interrupted; nothing changed")
			return failureErr(errPartial)
		}

		res, errs := doc.Parse(saved)
		if len(errs) > 0 {
			for _, err := range errs {
				a.warn("%v", err)
			}
			if saved == text {
				// The errors were shown and the document saved as it
				// was: give up rather than reopen forever.
				return failureErr(errors.New("the document still has errors; nothing changed"))
			}
			text = editdoc.Reopen(saved, errs)
			continue
		}
		// Edit again reopens what was saved, without the old errors.
		text = editdoc.Reopen(saved, nil)
		for _, w := range res.Warnings {
			a.warn("%s", w)
		}
		if res.Empty() {
			fmt.Fprintln(a.stdout, "no changes")
			return nil
		}

		plans, err := r.propose(ctx, res)
		if err != nil {
			return err
		}
		switch md {
		case dryRun:
			if r.skipped > 0 {
				return failureErr(errPartial)
			}
			return nil
		case interactive:
			answer := a.ask("Apply these edits?", []choice{{"a", "apply"}, {"e", "edit again"}, {"d", "discard"}}, "d")
			if ctx.Err() != nil {
				a.warn("interrupted; nothing changed")
				return failureErr(errPartial)
			}
			switch answer {
			case "e":
				r.skipped = 0
				continue
			case "d":
				fmt.Fprintln(a.stdout, "discarded; nothing changed")
				return nil
			}
		}
		return r.apply(ctx, plans)
	}
}

// runEditor writes text to file, opens it in $EDITOR on the terminal, and
// returns what was saved.
func (a *app) runEditor(ctx context.Context, file, text string) (string, error) {
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		return "", err
	}
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	// Not tied to ctx: an editor is left to exit on its own.
	cmd := exec.Command("sh", "-c", editor+` "$@"`, editor, file)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = a.editorIn, a.editorOut, a.stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return text, nil
		}
		return "", fmt.Errorf("editor %s: %w; nothing changed", editor, err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// propose plans each edited album with its pin changes in memory, prints
// the changes and the resulting tag and path diff, and resolves outside
// edits. It returns the plans that can be applied.
func (r *editRun) propose(ctx context.Context, res *editdoc.Result) ([]*apply.Plan, error) {
	a, s := r.app, r.s
	// Files are reread, so an edit made during the editor session is seen
	// even when it kept the file's size and mtime.
	planner := &apply.Planner{Root: s.master, Policy: s.policy, Fresh: true}

	edited := map[int64]bool{}
	r.edited = nil
	var plans []*apply.Plan
	for _, e := range res.Edits {
		edited[e.Album.Row.ID] = true
		r.edited = append(r.edited, e.Album)
		p := planner.Plan(ctx, withPins(e.Album, e), nil)
		p.Pins, p.Unpins = e.Pins, e.Unpins
		plans = append(plans, p)
	}
	others := map[string]string{}
	for _, al := range r.all {
		if edited[al.Row.ID] {
			continue
		}
		if d := s.policy.Desired(al); d.Paths.Dir != "" {
			others[paths.Fold(d.Paths.Dir)] = al.Dir()
		}
	}
	r.others = others
	apply.CheckCollisions(plans, others)

	var out []*apply.Plan
	for i, p := range plans {
		if err := apply.RecordObservations(ctx, s.db.Q, p); err != nil {
			return nil, failureErr(err)
		}
		printEdit(a, res.Edits[i], p)
		if len(p.Blockers) > 0 {
			reason := "skipped: blocked; edits to this album are not saved"
			if r.md == dryRun {
				reason = "would skip: blocked"
			}
			fmt.Fprintf(a.stdout, "  %s\n\n", reason)
			r.skipped++
			continue
		}
		fmt.Fprintln(a.stdout)
		resolved, ok, err := a.resolveConflicts(ctx, r.md, planner, p, "edits to this album are not saved; run turnip edit without --apply")
		if err != nil {
			return nil, err
		}
		if !ok {
			r.skipped++
			continue
		}
		out = append(out, resolved)
	}
	// A pin chosen at a conflict can move an album, and a skipped album's
	// stored pins still hold, so the final plans are checked again.
	kept, dropped := r.settle(out)
	for _, p := range dropped {
		reason := "skipped: blocked; edits to this album are not saved"
		if r.md == dryRun {
			reason = "would skip: blocked"
		}
		fmt.Fprintf(a.stdout, "== %s\n", p.Album.Dir())
		for _, b := range p.Blockers {
			fmt.Fprintf(a.stdout, "  blocked   %s\n", b)
		}
		fmt.Fprintf(a.stdout, "  %s\n\n", reason)
		r.skipped++
	}
	return kept, nil
}

// settle drops plans whose directories collide with each other or with
// the desired directory of any other album: those not edited, and edited
// albums without a plan, whose stored pins still hold. Dropping a plan
// frees nothing and reserves its album's stored directory, so it repeats
// until nothing more drops.
func (r *editRun) settle(plans []*apply.Plan) (kept, dropped []*apply.Plan) {
	for {
		live := map[int64]bool{}
		for _, p := range plans {
			live[p.Album.Row.ID] = true
		}
		others := maps.Clone(r.others)
		for _, al := range r.edited {
			if live[al.Row.ID] {
				continue
			}
			if d := r.s.policy.Desired(al); d.Paths.Dir != "" {
				others[paths.Fold(d.Paths.Dir)] = al.Dir()
			}
		}
		apply.CheckCollisions(plans, others)
		var next []*apply.Plan
		for _, p := range plans {
			if len(p.Blockers) == 0 {
				next = append(next, p)
			} else {
				dropped = append(dropped, p)
			}
		}
		if len(next) == len(plans) {
			return next, dropped
		}
		plans = next
	}
}

// withPins returns a copy of an album with an edit's pin changes applied
// in memory.
func withPins(al *catalog.Album, e *editdoc.Edit) *catalog.Album {
	c := *al
	c.Pins = slices.Clone(al.Pins)
	drop := func(p dbq.Pin) {
		c.Pins = slices.DeleteFunc(c.Pins, func(old dbq.Pin) bool {
			return old.Field == p.Field && old.TrackID == p.TrackID
		})
	}
	for _, p := range e.Unpins {
		drop(p)
	}
	for _, p := range e.Pins {
		drop(p)
		c.Pins = append(c.Pins, p)
	}
	return &c
}

// printEdit prints an album's pin changes and the file changes they make.
func printEdit(a *app, e *editdoc.Edit, p *apply.Plan) {
	var lines []string
	for _, c := range e.Changes {
		name := c.Field
		if c.Track != nil {
			name = filepath.Base(c.Track.Row.Path) + " " + c.Field
		}
		f, _ := meta.Lookup(c.Field)
		if c.Unpin {
			lines = append(lines, fmt.Sprintf("unpin     %s: %s -> %s (upstream)", name, shown(f, c.Old), shown(f, c.New)))
			continue
		}
		lines = append(lines, fmt.Sprintf("pin       %s: %s -> %s", name, shown(f, c.Old), shown(f, c.New)))
	}
	printPlanWith(a.stdout, p, false, lines)
}

// shown formats a field value in pin form for a proposal.
func shown(f meta.Field, v string) string {
	switch {
	case v == "" && f.Type != meta.Bool:
		return `""`
	case f.Type == meta.Bool:
		return fmt.Sprint(meta.ParseBool(v))
	case f.Type == meta.Int:
		return v
	default:
		return cell(fmt.Sprintf("%q", v))
	}
}

// apply rechecks each album's files, commits every approved album's pin
// changes in one transaction, then writes the files album by album.
func (r *editRun) apply(ctx context.Context, plans []*apply.Plan) error {
	a, s := r.app, r.s
	ex := &apply.Executor{Root: s.master, DB: s.db}
	var ready []*apply.Plan
	for _, p := range plans {
		if ctx.Err() != nil {
			a.warn("interrupted; nothing changed")
			return failureErr(errPartial)
		}
		if err := ex.Recheck(ctx, p); err != nil {
			a.warn("%s: %v; edits to this album were not saved", p.Album.Dir(), err)
			r.failed++
			continue
		}
		ready = append(ready, p)
	}
	// Albums refused above keep their stored pins, which may reserve a
	// directory another album was about to take.
	ready, dropped := r.settle(ready)
	for _, p := range dropped {
		a.warn("%s: %s; edits to this album were not saved", p.Album.Dir(), p.Blockers[0])
		r.failed++
	}

	work := context.WithoutCancel(ctx)
	if len(ready) > 0 {
		err := s.db.Tx(work, func(q *dbq.Queries) error {
			for _, p := range ready {
				if err := apply.CommitPins(work, q, p.Pins, p.Unpins); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return failureErr(err)
		}
		crash.Point(crash.IntentCommitted)
	}

	for i, p := range ready {
		// The pins are committed; Apply writes the files and commits any
		// analysis.
		p.Pins, p.Unpins = nil, nil
		if p.HasWork() {
			fmt.Fprintf(a.stderr, "turnip: applying %s (%d/%d)\n", p.Album.Dir(), i+1, len(ready))
		}
		err := ex.Apply(ctx, p)
		if errors.Is(err, apply.ErrInterrupted) {
			r.interrupted = true
			break
		}
		if err != nil {
			a.warn("%s: %v; its pins are saved, run turnip reconcile to finish", p.Album.Dir(), err)
			r.failed++
			continue
		}
		r.applied++
	}
	if ctx.Err() != nil {
		r.interrupted = true
	}

	fmt.Fprintf(a.stdout, "%d album(s) edited: %d applied, %d skipped, %d failed; %d file operations\n",
		len(plans)+r.skipped, r.applied, r.skipped, r.failed, ex.Done)
	if r.interrupted {
		a.warn("interrupted; the pins are saved and the rest is out of date. Run turnip reconcile to finish")
	}
	if r.interrupted || r.skipped > 0 || r.failed > 0 {
		return failureErr(errPartial)
	}
	return nil
}
