package tag

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
)

// Header names a release on a change screen: title, artist, year and
// country, and labels.
func Header(r *mb.Release) string {
	artist, _, _ := mb.Flatten(r.ArtistCredit)
	s := r.Title + " | " + artist
	when := r.Date
	if len(when) > 4 {
		when = when[:4]
	}
	if w := joinNonEmpty(" ", when, r.Country); w != "" {
		s += " | " + w
	}
	if l := r.Labels(); l != "" {
		s += " | " + l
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

// from says how the target was chosen: the album's turnip.toml, when it
// has one, names it.
func (pl *planner) from() Source {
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
	named := (pl.in.Disk != nil && pl.in.Disk.Release == id) || ReleaseInTags(pl.in.Album) == id
	return pl.in.Fetched && named
}

func (pl *planner) screen() {
	p := pl.p
	s := review.Album{From: pl.in.Album.Dir, To: pl.in.Album.Dir, Errors: p.Errors, Warnings: pl.warnings,
		Tolerance: pl.in.tolerance()}
	r := pl.in.Release
	line, source := "release: local", "from "+string(pl.from())
	if r != nil {
		s.Header = Header(r)
		line = "release: " + r.ID
		switch {
		case pl.refreshed():
			source += ", refreshed"
		case pl.in.Fetched:
			source += ", fetched"
		}
	} else {
		v := meta.Values{}
		if len(p.Effective) > 0 {
			v = p.Effective[0]
		}
		s.Header = joinNonEmpty(" | ", v.Get("album"), v.Get("albumartist"), "local")
	}
	if d := pl.in.Disk; d != nil && d.Release != pl.in.Target.Release {
		was := d.Release
		if was == "" {
			was = "local"
		}
		source += "; was " + was
	}
	s.Lines = append(s.Lines, line+" ("+source+")")

	for _, i := range meta.Order(pl.p.Effective, pl.in.Album.Names()) {
		f := pl.in.Album.Files[i]
		t := review.Track{From: f.Name, To: f.Name, Format: inspect.Format(f.Name), Length: f.Audio.Length}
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
			untabled = append(untabled, fmt.Sprintf("%s: keeps its own tags; e adds a table for it, or turnip inspect %s prints one",
				pl.files[i].Name, shellQuote(pl.in.Album.Path(pl.in.Album.Files[i]))))
		}
	}
	if len(untabled) > 0 {
		s.Sections = append(s.Sections, review.Section{Title: "NO TABLE", Lines: untabled})
	}
	s.Steps = p.IntentSteps()
	if len(p.Edits) > 0 {
		s.Steps = append(s.Steps, review.Step{Phase: "write",
			Action: retag.Files(len(p.Edits)) + ": " + strings.Join(review.TextParts(s.Tracks), ", ")})
	}
	p.Screen = s
}

// changes lists every text tag of file i, old against new, with why.
func (pl *planner) changes(i int) []review.Change {
	f := pl.in.Album.Files[i]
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
		c.Detail = known && (fd.Detail || (fd.Name == "disc" && pl.p.Effective[i].Int("discs") <= 1))
		switch {
		case len(c.New) == 0 && known && len(want[fd.Tags[0]]) > 0 && tag != fd.Tags[0]:
			// Another spelling of a field written under its main tag.
			c.Spelling = true
			c.Reason = "replaced by " + fd.Tags[0]
			if slices.Equal(c.Old, want[fd.Tags[0]]) {
				c.Reason = "same as " + fd.Tags[0]
			}
		case len(c.New) == 0 && known && fd.Type == meta.Bool && !slices.ContainsFunc(c.Old, meta.ParseBool):
			// A false flag, such as COMPILATION=0, means what no tag does.
			c.Spelling = true
			c.Reason = "same as unset"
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
	// Registry order, a field's main tag before its other spellings.
	other := func(tag string) bool { f, ok := meta.ForTag(tag); return ok && f.Tags[0] != tag }
	slices.SortStableFunc(out, func(a, b review.Change) int {
		return cmp.Or(cmp.Compare(tagRank(a.Tag), tagRank(b.Tag)), compareBool(other(a.Tag), other(b.Tag)))
	})
	return mergeSpellings(foldSpellings(out))
}

// foldSpellings gives a field whose main tag had no value the value of
// the other spelling it replaces, so the screen shows "DATE: 1959 (YEAR)
// -> 1997" as one change.
func foldSpellings(changes []review.Change) []review.Change {
	for _, c := range changes {
		if !c.Spelling {
			continue
		}
		fd, _ := meta.ForTag(c.Tag)
		i := slices.IndexFunc(changes, func(m review.Change) bool { return m.Tag == fd.Tags[0] })
		if i >= 0 && len(changes[i].Old) == 0 && changes[i].OldTag == "" {
			changes[i].Old, changes[i].OldTag = c.Old, c.Tag
		}
	}
	return changes
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// mergeSpellings puts removed spellings of one field that hold the same
// value on one line: "ALBUM ARTIST, ALBUM_ARTIST: ... (same as ALBUMARTIST)",
// or "LYRICS, UNSYNCEDLYRICS: ..." when nothing replaces them.
func mergeSpellings(changes []review.Change) []review.Change {
	var out []review.Change
	at := map[string]int{}
	for _, c := range changes {
		fd, known := meta.ForTag(c.Tag)
		if !c.Spelling && (c.Flag == "" || !known) {
			out = append(out, c)
			continue
		}
		key := fd.Name + "\x00" + c.Reason + "\x00" + c.Flag + "\x00" + strings.Join(c.Old, "\x01")
		if i, ok := at[key]; ok {
			out[i].Tag += ", " + c.Tag
			continue
		}
		at[key] = len(out)
		out = append(out, c)
	}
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

// shellQuote quotes a path to paste into sh or fish: bare when it is
// plain, else in single quotes.
func shellQuote(s string) string {
	safe := func(r rune) bool {
		return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+,:@%", r)
	}
	plain := s != "" && !strings.ContainsFunc(s, func(r rune) bool { return !safe(r) })
	if plain {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
