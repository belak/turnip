package tag

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/review"
)

// Header names a release on a change screen: title, artist, year and
// country, and labels.
func Header(r *mb.Release) string {
	artist, _, _ := mb.Flatten(r.ArtistCredit)
	s := r.Title + " · " + artist
	when := r.Date
	if len(when) > 4 {
		when = when[:4]
	}
	if w := joinNonEmpty(" ", when, r.Country); w != "" {
		s += " · " + w
	}
	if l := r.Labels(); l != "" {
		s += " · " + l
	}
	return s
}

func joinNonEmpty(sep string, parts ...string) string {
	out := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		if out != "" {
			out += sep
		}
		out += p
	}
	return out
}

// releaseTrack finds a release track by ID.
func releaseTrack(r *mb.Release, id string) (mb.TrackRef, bool) {
	for _, t := range r.Tracks() {
		if t.Track.ID == id {
			return t, true
		}
	}
	return mb.TrackRef{}, false
}

// pos is a file's position on the screen: its release position, else its
// effective disc and number.
func (pl *planner) pos(i int) string {
	if pl.in.Release != nil && pl.mapping != nil {
		ref, ok := releaseTrack(pl.in.Release, pl.mapping[i])
		if !ok {
			return "?"
		}
		if len(pl.in.Release.Media) > 1 {
			return fmt.Sprintf("%d-%d", ref.Disc, ref.Track.Position)
		}
		return strconv.Itoa(ref.Track.Position)
	}
	v := pl.p.Effective[i]
	switch {
	case !v.Has("number"):
		return "-"
	case v.Int("discs") > 1:
		return fmt.Sprintf("%d-%d", v.Int("disc"), v.Int("number"))
	default:
		return strconv.Itoa(v.Int("number"))
	}
}

// order returns the files in screen order: by effective disc and number,
// then name.
func (pl *planner) order() []int {
	idx := make([]int, len(pl.files))
	for i := range idx {
		idx[i] = i
	}
	eff := pl.p.Effective
	slices.SortStableFunc(idx, func(x, y int) int {
		return cmp.Or(
			cmp.Compare(eff[x].Int("disc"), eff[y].Int("disc")),
			cmp.Compare(eff[x].Int("number"), eff[y].Int("number")),
			cmp.Compare(pl.files[x].Name, pl.files[y].Name),
		)
	})
	return idx
}

// from says how the target was chosen: the album's turnip.toml, when it
// has one, names it.
func (pl *planner) from() string {
	if pl.in.Disk != nil {
		return FromIntent
	}
	return pl.in.From
}

// refreshed reports whether the release was fetched as a refresh: asked
// for with --refresh, or missing from the cache for an album that already
// names it.
func (pl *planner) refreshed() bool {
	if pl.in.Refresh {
		return true
	}
	id := pl.in.Release.ID
	named := (pl.in.Disk != nil && pl.in.Disk.Release == id) || TagRelease(pl.a) == id
	return pl.in.Fetched && named
}

func (pl *planner) screen() {
	p := pl.p
	s := review.Album{Files: len(pl.files), From: pl.a.Dir, To: pl.a.Dir, Errors: p.Errors, Warnings: pl.warnings}
	r := pl.in.Release
	if r != nil {
		s.Header = Header(r)
		line := "release  " + r.ID + "  from " + pl.from()
		switch {
		case pl.refreshed():
			line += ", refreshed from MusicBrainz"
		case pl.in.Fetched:
			line += ", fetched from MusicBrainz"
		}
		s.Lines = append(s.Lines, line)
	} else {
		v := meta.Values{}
		if len(p.Effective) > 0 {
			v = p.Effective[0]
		}
		s.Header = joinNonEmpty(" · ", v.Get("album"), v.Get("albumartist"), "local")
		s.Lines = append(s.Lines, "local album  from "+pl.from())
	}
	if d := pl.in.Disk; d != nil && d.Release != pl.in.Target.Release {
		was := d.Release
		if was == "" {
			was = "local"
		}
		s.Lines = append(s.Lines, "was      "+was)
	}

	for _, i := range pl.order() {
		f := pl.a.Files[i]
		t := review.Track{Pos: pl.pos(i), From: f.Name, To: f.Name, Length: f.Audio.Length}
		if r != nil && pl.mapping != nil {
			if ref, ok := releaseTrack(r, pl.mapping[i]); ok {
				if ms, ok := ref.Track.LengthMS(); ok {
					t.Want = time.Duration(ms) * time.Millisecond
				}
			}
		}
		t.Changes = pl.changes(i)
		s.Tracks = append(s.Tracks, t)
	}

	var untabled []string
	for i, seeded := range pl.seeded {
		if seeded {
			untabled = append(untabled, fmt.Sprintf("%s keeps its own tags; to change them, add [track.%q]",
				pl.files[i].Name, pl.files[i].AudioID))
		}
	}
	if len(untabled) > 0 {
		s.Sections = append(s.Sections, review.Section{Title: "NO TABLE", Lines: untabled})
	}
	switch {
	case p.Intent == nil:
	case pl.in.Disk == nil:
		s.Notes = append(s.Notes, intent.FileName+": will be created")
	default:
		s.Notes = append(s.Notes, intent.FileName+": will be written as edited")
	}
	p.Screen = s
}

// changes lists every text tag of file i, old against new, with why.
func (pl *planner) changes(i int) []review.Change {
	f := pl.a.Files[i]
	old := textTags(f.Tags)
	want := pl.want[i]
	keys := map[string]bool{}
	for k := range old {
		keys[k] = true
	}
	for k := range want {
		keys[k] = true
	}
	var out []review.Change
	for _, tag := range slices.Sorted(maps.Keys(keys)) {
		c := review.Change{Tag: tag, Old: old[tag], New: want[tag]}
		fd, known := meta.ForTag(tag)
		switch {
		case len(c.New) == 0:
			c.Reason = review.ReasonRemoved
			if known && fd.Editable && pl.allowed[fd.Name] && len(pl.p.Effective[i][fd.Name]) == 0 {
				c.Flag = review.LostFlag
			}
		case pl.in.Target.Local:
			c.Reason = review.ReasonLocal
		case known && pl.overridden(i, fd.Name):
			c.Reason = review.ReasonOverride
		default:
			c.Reason = review.ReasonMB
		}
		out = append(out, c)
	}
	slices.SortStableFunc(out, func(a, b review.Change) int { return cmp.Compare(tagRank(a.Tag), tagRank(b.Tag)) })
	return out
}

func (pl *planner) overridden(i int, field string) bool {
	if _, ok := pl.track[i].Lookup(field); ok {
		return true
	}
	_, ok := pl.album.Lookup(field)
	return ok
}

// tagRank orders tags as the registry orders fields, others after.
func tagRank(tag string) int {
	if f, ok := meta.ForTag(tag); ok {
		for i, g := range meta.Fields() {
			if g.Name == f.Name {
				return i
			}
		}
	}
	return len(meta.Fields())
}
