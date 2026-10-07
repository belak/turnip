package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/apply"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/query"
	"github.com/belak/turnip/internal/roots"
)

func (a *app) showCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("show").SetParent(parent)
	check := flags.Bool(0, "check", "re-read the albums' files first")
	return &ff.Command{
		Name:      "show",
		Usage:     "turnip show [--check] QUERY",
		ShortHelp: "show each album's provenance: MusicBrainz, pinned, desired, file",
		LongHelp: "Prints a table per selected album with each field's MusicBrainz,\n" +
			"pinned, desired, and file value. MusicBrainz values come from the\n" +
			"accepted snapshot, with when it was accepted and fetched; show never\n" +
			"contacts MusicBrainz. File values come from the cached\n" +
			"observation, with its age; --check re-reads the files first. Rows\n" +
			"marked * differ between desired and file. Pinned values are listed in\n" +
			"their own column. Uncatalogued folders are inspected with\n" +
			"turnip import --dry-run PATH.\n\n" + query.Help,
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("show needs one QUERY; quote it"))
			}
			return a.show(ctx, args[0], *check)
		},
	}
}

func (a *app) show(ctx context.Context, src string, check bool) error {
	q, err := query.Compile(src)
	if err != nil {
		return usageErr(err)
	}
	s, err := a.openReader(ctx)
	if err != nil {
		return err
	}
	defer s.Close()
	if s.db == nil {
		fmt.Fprintln(a.stdout, "no catalog yet")
		return nil
	}

	all, err := catalog.Load(ctx, s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	selected, err := selectAlbums(s.policy, all, q)
	if err != nil {
		return usageErr(err)
	}
	if len(selected) == 0 {
		fmt.Fprintln(a.stdout, "no albums match")
		return nil
	}

	if check {
		// Reading files needs the root gate, so another tree mounted at
		// the master path never feeds the catalog's observations.
		if err := roots.Check(ctx, s.db.Q, config.MasterKind, s.master.Path); err != nil {
			return usageErr(err)
		}
	}
	failed := 0
	for _, al := range selected {
		if check {
			p := (&apply.Planner{Root: s.master, Policy: s.policy, Fresh: true}).Plan(ctx, al, nil)
			if err := apply.RecordObservations(ctx, s.db.Q, p); err != nil {
				return failureErr(err)
			}
			for _, b := range p.Blockers {
				a.warn("%s: %s", al.Dir(), b)
			}
			if al, err = catalog.LoadAlbum(ctx, s.db.Q, al.Row.ID); err != nil {
				return failureErr(err)
			}
		}
		if err := showAlbum(a.stdout, s.policy, al); err != nil {
			a.warn("%s: %v", al.Dir(), err)
			failed++
		}
		fmt.Fprintln(a.stdout)
	}
	if failed > 0 {
		return failureErr(errPartial)
	}
	return nil
}

func showAlbum(w io.Writer, pol catalog.Policy, al *catalog.Album) error {
	d := pol.Desired(al)
	m := d.Meta
	observed := make([]map[string][]string, len(al.Tracks))
	oldest := ""
	for i, t := range al.Tracks {
		tags, err := catalog.DecodeTags(t.Row.ObservedTags)
		if err != nil {
			return err
		}
		observed[i] = tags
		if oldest == "" || t.Row.ObservedAt < oldest {
			oldest = t.Row.ObservedAt
		}
	}

	source := "as-is (no MusicBrainz match)"
	var up *meta.Album
	if al.Release != nil {
		source = "mb:" + al.Release.ID
		if r := al.ReleaseRow; r != nil {
			source += fmt.Sprintf("  accepted %s (fetched %s)", shortTime(r.AcceptedAt), age(r.FetchedAt))
		}
		up = pol.Upstream(al)
	}
	mbValue := func(f meta.Field, v func(*meta.Album) string) string {
		if up == nil || !fromMB(f) {
			return "-"
		}
		return dash(v(up))
	}
	year := ""
	if m.Year != 0 {
		year = fmt.Sprintf(" (%d)", m.Year)
	}
	fmt.Fprintf(w, "%s%s  %s  %s  added %s  files observed %s\n",
		dash(m.Album), year, dash(m.AlbumArtist), source, shortTime(al.Row.AddedAt), age(oldest))

	albumPins, trackPins := map[string]string{}, map[int64]map[string]string{}
	for _, p := range al.Pins {
		if !p.TrackID.Valid {
			albumPins[p.Field] = p.Value
			continue
		}
		if trackPins[p.TrackID.Int64] == nil {
			trackPins[p.TrackID.Int64] = map[string]string{}
		}
		trackPins[p.TrackID.Int64][p.Field] = p.Value
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(differs bool, field, mb, pinned, desired, file string) {
		mark := " "
		if differs {
			mark = "*"
		}
		fmt.Fprintf(tw, "%s%s\t%s\t%s\t%s\t%s\n", mark, field, mb, pinned, cell(desired), cell(file))
	}
	pinCell := func(pins map[string]string, name string) string {
		v, ok := pins[name]
		switch {
		case !ok:
			return "-"
		case v == "":
			return `pinned ""`
		default:
			return "pinned " + v
		}
	}
	row(false, "Field", "MusicBrainz", "Pinned", "Desired", "File")

	for _, f := range meta.ScopeFields(meta.AlbumScope) {
		if f.Type == meta.Image {
			continue
		}
		desired := m.Value(f.Name)
		file, mixed := albumFileValue(observed, f)
		if _, pinned := albumPins[f.Name]; desired == "" && file == "" && !pinned {
			continue
		}
		differs := mixed || (len(f.Tags) > 0 && !sameValue(f, desired, file))
		row(differs, f.Name, mbValue(f, func(m *meta.Album) string { return m.Value(f.Name) }), pinCell(albumPins, f.Name), dash(desired), dash(file))
	}

	current := al.Dir()
	row(d.Paths.Dir != current, "path", "-", "-", dash(d.Paths.Dir)+"/", current+"/")

	coverFile := "none"
	if c := al.Cover(); c != nil {
		coverFile = c.Path
	}
	desiredCover := "none"
	if c := al.Cover(); c != nil {
		desiredCover = catalog.CoverPath(d.Paths.Dir, formatOf(c.Path))
	}
	row(desiredCover != coverFile && coverFile != "none", "art", "-", "-", desiredCover, coverFile)

	for i, t := range al.Tracks {
		label := trackLabel(m, m.Tracks[i])
		pins := trackPins[t.Row.ID]
		matched := up != nil && up.Tracks[i].MBReleaseTrackID != "" && t.Row.MbReleasetrackid != ""
		if up != nil && !matched {
			row(false, "unmatched "+label, "-", "-", "local track, from its import tags", "-")
		}
		for _, f := range meta.ScopeFields(meta.TrackScope) {
			file := strings.Join(meta.TagValues(observed[i], f.Tags), "; ")
			if f.Type == meta.Analysis {
				desired := strings.Join(d.Tags[i][f.Tags[0]], "; ")
				if desired != "" || file != "" {
					row(desired != file, f.Name+" "+label, "-", "-", dash(desired), dash(file))
				}
				continue
			}
			desired := m.Tracks[i].Value(f.Name)
			if _, pinned := pins[f.Name]; desired == "" && file == "" && !pinned {
				continue
			}
			mbv := "-"
			if matched {
				mbv = mbValue(f, func(m *meta.Album) string { return m.Tracks[i].Value(f.Name) })
			}
			row(!sameValue(f, desired, file), f.Name+" "+label, mbv, pinCell(pins, f.Name), dash(desired), dash(file))
		}
		embedded := "-"
		if t.Row.ObservedArt != "" {
			embedded = "front cover " + t.Row.ObservedArt[:12]
		}
		desiredArt := "-"
		if c := al.Cover(); c != nil && c.EmbedHash != "" {
			desiredArt = "front cover " + c.EmbedHash[:12]
		}
		if embedded != "-" || desiredArt != "-" {
			row(embedded != desiredArt, "embedded "+label, "-", "-", desiredArt, embedded)
		}
		row(d.Paths.Tracks[i] != t.Row.Path, "path "+label, "-", "-", dash(d.Paths.Tracks[i]), t.Row.Path)
		if t.Row.Missing == 1 {
			row(true, "missing "+label, "-", "-", "-", "file not found")
		}
		if stripped := unmanaged(observed[i]); len(stripped) > 0 {
			row(true, "stripped "+label, "-", "-", "-", strings.Join(stripped, ", "))
		}
	}
	return tw.Flush()
}

// fromMB reports whether a field's upstream value comes from MusicBrainz
// for a matched album; genre and lyrics come from the import snapshot.
func fromMB(f meta.Field) bool {
	switch f.Name {
	case "genre", "lyrics":
		return false
	}
	return f.Type != meta.Analysis && f.Type != meta.Image
}

func formatOf(path string) string {
	if strings.EqualFold(filepath.Ext(path), ".png") {
		return "png"
	}
	return "jpeg"
}

// trackLabel is "(N)", or "(D.NN)" on multi-disc albums.
func trackLabel(m *meta.Album, t *meta.Track) string {
	if m.Discs > 1 {
		return fmt.Sprintf("(%d.%02d)", t.Disc, t.Number)
	}
	return fmt.Sprintf("(%d)", t.Number)
}

// albumFileValue summarizes an album field across files. When the files
// disagree it lists each value with its count and reports mixed.
func albumFileValue(files []map[string][]string, f meta.Field) (string, bool) {
	if len(f.Tags) == 0 {
		return "", false
	}
	counts := map[string]int{}
	var order []string
	for _, tags := range files {
		v := strings.Join(meta.TagValues(tags, f.Tags), "; ")
		if counts[v] == 0 {
			order = append(order, v)
		}
		counts[v]++
	}
	if len(order) <= 1 {
		if len(order) == 0 {
			return "", false
		}
		return order[0], false
	}
	parts := make([]string, 0, len(order))
	for _, v := range order {
		parts = append(parts, fmt.Sprintf("%s (%d)", dash(v), counts[v]))
	}
	return "mixed: " + strings.Join(parts, ", "), true
}

// sameValue compares a desired value with a file's, by the field's type.
// Absent equals zero for numbers and false for flags.
func sameValue(f meta.Field, desired, file string) bool {
	switch f.Type {
	case meta.Int:
		return meta.ParseInt(desired) == meta.ParseInt(file)
	case meta.Bool:
		return meta.ParseBool(desired) == meta.ParseBool(file)
	default:
		return desired == file
	}
}

// unmanaged lists tags outside the registry, which a write strips.
func unmanaged(tags map[string][]string) []string {
	var out []string
	for k := range tags {
		if !meta.IsKeptTag(k) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func shortTime(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ts
	}
	return t.Local().Format("2006-01-02")
}

// age describes how long ago a catalog timestamp was.
func age(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return "at an unknown time"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}
