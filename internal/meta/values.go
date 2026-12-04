package meta

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/belak/turnip/internal/mb"
)

// VariousArtists is the albumartist that marks a compilation even without
// a MusicBrainz flag.
const VariousArtists = "Various Artists"

// Values holds one track's field values by field name. A field that is
// absent or has no values is empty. Integers are decimal strings and a
// true flag is "1".
type Values map[string][]string

// Get returns a field's first value, or "".
func (v Values) Get(name string) string {
	if vs := v[name]; len(vs) > 0 {
		return vs[0]
	}
	return ""
}

// Has reports whether a field has a value.
func (v Values) Has(name string) bool { return len(v[name]) > 0 }

// Int returns a field's value as an integer, or 0.
func (v Values) Int(name string) int { return ParseInt(v.Get(name)) }

// Bool returns a flag field's value.
func (v Values) Bool(name string) bool { return ParseBool(v.Get(name)) }

// Set sets a field, removing it when vals holds nothing but empty strings.
func (v Values) Set(name string, vals ...string) {
	var kept []string
	for _, s := range vals {
		if s != "" {
			kept = append(kept, s)
		}
	}
	if len(kept) == 0 {
		delete(v, name)
		return
	}
	v[name] = kept
}

// Clone returns a deep copy.
func (v Values) Clone() Values {
	out := make(Values, len(v))
	for k, vs := range v {
		out[k] = slices.Clone(vs)
	}
	return out
}

// Where a track's featured artists go, for FromRelease.
const (
	// FeaturedInArtist keeps the credit: artist "A feat. B".
	FeaturedInArtist = "artist"
	// FeaturedInTitle moves it: artist "A", title "Song (feat. B)".
	FeaturedInTitle = "title"
	// FeaturedNone drops it: artist "A", title "Song".
	FeaturedNone = "none"
)

// ValidFeatured reports whether s names a place for featured artists.
func ValidFeatured(s string) bool {
	return s == FeaturedInArtist || s == FeaturedInTitle || s == FeaturedNone
}

// FromRelease returns the MusicBrainz values of one release track, and
// false when the release has no track with that ID. Derived fields are
// left for Derive. featured says where the track's featured artists go
// (FeaturedInArtist when empty): in its artist, as credited, in its title,
// or nowhere. The artist IDs keep them in every case.
func FromRelease(r *mb.Release, releaseTrackID, featured string) (Values, bool) {
	var ref mb.TrackRef
	found := false
	for _, t := range r.Tracks() {
		if t.Track.ID == releaseTrackID {
			ref, found = t, true
			break
		}
	}
	if !found {
		return nil, false
	}

	v := Values{}
	albumArtist, albumArtistSort, albumArtistIDs := mb.Flatten(r.ArtistCredit)
	v.Set("album", r.Title)
	v.Set("albumartist", albumArtist)
	v.Set("albumartist_sort", albumArtistSort)
	v.Set("mb_albumartistid", albumArtistIDs...)
	v.Set("date", r.Date)
	v.Set("original_date", r.ReleaseGroup.FirstReleaseDate)
	if mb.IsVariousArtists(r.ArtistCredit) || albumArtist == VariousArtists {
		v.Set("compilation", "1")
	}
	v.Set("mb_albumid", r.ID)
	v.Set("mb_releasegroupid", r.ReleaseGroup.ID)

	mt := ref.Track
	credit := mt.ArtistCredit
	if len(credit) == 0 {
		credit = r.ArtistCredit
	}
	artist, _, artistIDs := mb.Flatten(credit)
	title := mt.Title
	if main, feat := mb.SplitFeatured(credit); len(feat) > 0 && featured != FeaturedInArtist && featured != "" {
		artist, _, _ = mb.Flatten(main)
		if featured == FeaturedInTitle {
			names, _, _ := mb.Flatten(feat)
			title += " (feat. " + names + ")"
		}
	}
	composer, composerSort := mt.Recording.Composers()
	v.Set("title", title)
	v.Set("artist", artist)
	v.Set("mb_artistid", artistIDs...)
	v.Set("composer", composer)
	v.Set("composer_sort", composerSort)
	v.Set("disc", formatInt(ref.Disc))
	v.Set("number", strconv.Itoa(mt.Position))
	v.Set("mb_trackid", mt.Recording.ID)
	v.Set("mb_releasetrackid", mt.ID)
	return v, true
}

// FromTags reads the stored fields from a file's tags, each from the first
// of its tags present. Integers drop any "/total" and flags become "1".
func FromTags(fileTags map[string][]string) Values {
	v := Values{}
	for _, f := range StoredFields() {
		vals := TagValues(fileTags, f.Tags)
		switch {
		case len(vals) == 0:
		case f.Type == Int:
			if n, ok := ParseNumber(vals[0]); ok && (n > 0 || f.Zero) {
				v.Set(f.Name, strconv.Itoa(n))
			}
		case f.Type == Bool:
			if ParseBool(vals[0]) {
				v.Set(f.Name, "1")
			}
		case f.Multi():
			v.Set(f.Name, vals...)
		default:
			v.Set(f.Name, vals[0])
		}
	}
	if v.Get("albumartist") == VariousArtists {
		v.Set("compilation", "1")
	}
	return v
}

// Derive returns copies of an album's tracks with the derived fields set:
// year from date, discs as the highest disc number (at least media, the
// release's medium count), and disc_tracks as the number of tracks on each
// track's disc, pregap tracks not counted, for tracks with a number.
func Derive(tracks []Values, media int) []Values {
	discs := media
	perDisc := map[int]int{}
	for _, t := range tracks {
		discs = max(discs, t.Int("disc"))
		// A pregap track is not counted, as MusicBrainz does not.
		if t.Int("number") > 0 {
			perDisc[t.Int("disc")]++
		}
	}
	out := make([]Values, len(tracks))
	for i, t := range tracks {
		d := t.Clone()
		d.Set("year", formatInt(yearOf(t.Get("date"))))
		d.Set("discs", formatInt(discs))
		if t.Has("number") {
			d.Set("disc_tracks", formatInt(perDisc[t.Int("disc")]))
		}
		out[i] = d
	}
	return out
}

// Tags returns the file tags for a track's values, derived fields
// included: each field's canonical tag, with empty fields left out.
// ReplayGain tags are added by the caller.
func Tags(v Values) map[string][]string {
	out := map[string][]string{}
	for _, f := range registry {
		if len(f.Tags) == 0 || f.Type == Analysis {
			continue
		}
		vals := v[f.Name]
		if f.Type == Bool && len(vals) > 0 {
			if !ParseBool(vals[0]) {
				continue
			}
			vals = []string{"1"}
		}
		if len(vals) > 0 {
			out[f.Tags[0]] = slices.Clone(vals)
		}
	}
	return out
}

// TagValues returns the values of the first of tags present in a file's
// tag map.
func TagValues(fileTags map[string][]string, tags []string) []string {
	for _, tag := range tags {
		if v, ok := fileTags[tag]; ok && len(v) > 0 {
			return v
		}
	}
	return nil
}

// ParseNumber reads "N" or "N/M" as N, 0 included, reporting false for
// anything else.
func ParseNumber(s string) (int, bool) {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "/")
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// ParseInt reads "N" or "N/M" as N. Anything else is 0.
func ParseInt(s string) int {
	n, _ := ParseNumber(s)
	return n
}

// ParseBool reads a flag tag such as COMPILATION.
func ParseBool(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

// yearOf returns the leading four-digit year of a date, or 0.
func yearOf(date string) int {
	if len(date) < 4 {
		return 0
	}
	n, err := strconv.Atoi(date[:4])
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func formatInt(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// Order returns track indexes in change-screen order: by disc, then
// number, then name. names aligns with values.
func Order(values []Values, names []string) []int {
	idx := make([]int, len(values))
	for i := range idx {
		idx[i] = i
	}
	slices.SortStableFunc(idx, func(x, y int) int {
		return cmp.Or(
			cmp.Compare(values[x].Int("disc"), values[y].Int("disc")),
			cmp.Compare(values[x].Int("number"), values[y].Int("number")),
			cmp.Compare(names[x], names[y]),
		)
	})
	return idx
}
