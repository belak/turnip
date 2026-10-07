package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
)

func (a *app) statusCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("status").SetParent(parent)
	art := flags.Bool(0, "art", "list albums without cover art")
	return &ff.Command{
		Name:      "status",
		Usage:     "turnip status [--art]",
		ShortHelp: "summarize library state and say what to run next",
		LongHelp: "Summarizes the catalog from cached state, without reading music\n" +
			"files. Each line ends with the command that resolves it.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) > 0 {
				return usageErr(errors.New("status takes no arguments"))
			}
			return a.status(ctx, *art)
		},
	}
}

// cachedState is an album's state as the catalog last saw it.
type cachedState struct {
	outOfDate int
	conflicts int
	missing   int
	replaced  int
	analysis  bool
	// observed is the oldest observation a conflict or missing file rests
	// on.
	observed string
}

func (st *cachedState) saw(at string) {
	if st.observed == "" || at < st.observed {
		st.observed = at
	}
}

func albumState(pol catalog.Policy, al *catalog.Album) cachedState {
	var st cachedState
	d := pol.Desired(al)
	st.analysis = d.NeedsAnalysis
	desiredArt := ""
	cover := al.Cover()
	if cover != nil {
		desiredArt = cover.EmbedHash
		if cover.Path != catalog.CoverPath(d.Paths.Dir, formatOf(cover.Path)) {
			st.outOfDate++
		}
		if cover.Missing == 1 {
			st.missing++
			st.saw(cover.ObservedAt)
		}
	}
	for _, as := range al.Assets {
		if as.Kind != catalog.Cover && as.Missing == 1 {
			st.missing++
			st.saw(as.ObservedAt)
		}
	}
	for i, t := range al.Tracks {
		if t.Row.Missing == 1 {
			st.missing++
			st.saw(t.Row.ObservedAt)
			continue
		}
		if t.Row.ObservedAudio != "" && t.Row.ObservedAudio != t.Row.AudioMd5 {
			st.replaced++
			st.saw(t.Row.ObservedAt)
			continue
		}
		applied, err1 := catalog.DecodeTags(t.Row.AppliedTags)
		observed, err2 := catalog.DecodeTags(t.Row.ObservedTags)
		if err1 != nil || err2 != nil {
			st.outOfDate++
			continue
		}
		matchesApplied := t.Row.ObservedArt == t.Row.AppliedArt && catalog.SameTags(observed, applied)
		matchesDesired := !d.NeedsAnalysis && t.Row.ObservedArt == desiredArt && catalog.SameTags(observed, d.Tags[i])
		switch {
		case !matchesApplied && !matchesDesired:
			st.conflicts++
			st.saw(t.Row.ObservedAt)
		case d.NeedsAnalysis || !catalog.SameTags(applied, d.Tags[i]) || t.Row.AppliedArt != desiredArt ||
			t.Row.Path != d.Paths.Tracks[i]:
			st.outOfDate++
		}
	}
	return st
}

func (a *app) status(ctx context.Context, listArt bool) error {
	s, err := a.openReader(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	out := a.stdout
	if s.db == nil {
		fmt.Fprintf(out, "catalog: none yet; run: turnip doctor --init-root %q, then turnip import %q\n",
			s.cfg.Library.Master, s.cfg.Library.Master)
		return nil
	}

	roots, err := s.db.Q.ListRoots(ctx)
	if err != nil {
		return failureErr(err)
	}
	if !slices.ContainsFunc(roots, func(r dbq.Root) bool { return r.Kind == config.MasterKind }) {
		fmt.Fprintf(out, "master root: not initialized; run: turnip doctor --init-root %q\n", s.cfg.Library.Master)
	}

	switch state, err := s.gate(ctx); {
	case err != nil:
		return failureErr(err)
	case state == gateNotArmed:
		fmt.Fprintln(out, "config gate: not armed; run `turnip reconcile` once")
	case state == gateBlocked:
		fmt.Fprintln(out, "config gate: blocked, the master policy changed since the last full reconcile; run: turnip reconcile")
	default:
		fmt.Fprintln(out, "config gate: clear")
	}

	albums, err := catalog.Load(ctx, s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	var tracks, outOfDate, outAlbums, conflicts, conflictAlbums, missing, missingAlbums, analysis, asIs, replaced int
	var noArt []string
	var conflictSeen, missingSeen cachedState
	for _, al := range albums {
		tracks += len(al.Tracks)
		st := albumState(s.policy, al)
		if st.outOfDate > 0 || st.analysis {
			outOfDate += st.outOfDate
			outAlbums++
		}
		if st.analysis {
			analysis++
		}
		if st.conflicts > 0 {
			conflicts += st.conflicts
			conflictAlbums++
			conflictSeen.saw(st.observed)
		}
		replaced += st.replaced
		if st.missing > 0 {
			missing += st.missing
			missingAlbums++
			missingSeen.saw(st.observed)
		}
		if al.Row.Matched == 0 {
			asIs++
		}
		if al.Cover() == nil {
			noArt = append(noArt, al.Dir())
		}
	}
	fmt.Fprintf(out, "catalog: %d album(s), %d track(s)\n", len(albums), tracks)
	if outAlbums > 0 {
		fmt.Fprintf(out, "master: %d file(s) out of date in %d album(s), %d needing analysis; run: turnip reconcile\n",
			outOfDate, outAlbums, analysis)
	}
	if conflicts > 0 {
		fmt.Fprintf(out, "conflicts: %d track(s) in %d album(s) edited outside Turnip (observed %s); run: turnip reconcile (interactively)\n",
			conflicts, conflictAlbums, age(conflictSeen.observed))
	}
	if missing > 0 {
		fmt.Fprintf(out, "missing: %d file(s) in %d album(s) (observed %s); restore them, then run: turnip reconcile\n",
			missing, missingAlbums, age(missingSeen.observed))
	}
	if replaced > 0 {
		fmt.Fprintf(out, "replaced: %d file(s) whose audio differs from the catalog; restore the originals, then run: turnip reconcile\n", replaced)
	}
	if asIs > 0 {
		fmt.Fprintf(out, "as-is: %d album(s) without a MusicBrainz match\n", asIs)
	}
	if len(noArt) > 0 {
		fmt.Fprintf(out, "art: %d album(s) without cover art; list them: turnip status --art\n", len(noArt))
	}
	if err := a.statusScan(ctx, s); err != nil {
		return err
	}
	if listArt {
		for _, dir := range noArt {
			fmt.Fprintf(out, "  no art: %s\n", dir)
		}
	}
	return nil
}

func (a *app) statusScan(ctx context.Context, s *session) error {
	at, ok, err := db.Setting(ctx, s.db.Q, db.SettingScanAt)
	if err != nil {
		return failureErr(err)
	}
	complete, _, err := db.Setting(ctx, s.db.Q, db.SettingScanComplete)
	if err != nil {
		return failureErr(err)
	}
	// forget records findings too, so there can be some before any scan.
	findings, err := s.db.Q.ListScanFindings(ctx)
	if err != nil {
		return failureErr(err)
	}
	if !ok {
		fmt.Fprintln(a.stdout, "scan: never run; run: turnip doctor --scan")
	}
	counts := map[string]int{}
	for _, f := range findings {
		counts[f.Kind]++
	}
	if ok {
		state := "complete"
		if complete != "true" {
			state = "incomplete, so nothing was recorded as missing"
		}
		fmt.Fprintf(a.stdout, "scan: last doctor --scan %s (%s)\n", age(at), state)
	}
	if n := counts["uncatalogued"]; n > 0 {
		fmt.Fprintf(a.stdout, "  %d uncatalogued album director(ies); run: turnip import --dry-run PATH\n", n)
	}
	if n := counts["missing"]; n > 0 {
		fmt.Fprintf(a.stdout, "  %d missing file(s); restore them, then run: turnip reconcile\n", n)
	}
	if n := counts["changed"]; n > 0 {
		fmt.Fprintf(a.stdout, "  %d file(s) changed outside Turnip; run: turnip reconcile\n", n)
	}
	for _, f := range findings {
		fmt.Fprintf(a.stdout, "  %s: %s%s\n", f.Kind, f.Path, suffix(f.Detail))
	}
	return nil
}

func suffix(detail string) string {
	if detail == "" {
		return ""
	}
	return " (" + detail + ")"
}
