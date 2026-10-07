package meta

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// VariousArtists is the albumartist that marks a compilation even without
// a MusicBrainz flag.
const VariousArtists = "Various Artists"

// Album is the desired metadata of one album.
type Album struct {
	Album            string
	AlbumArtist      string
	AlbumArtistSort  string
	Genre            string
	Date             string
	OriginalDate     string
	Compilation      bool
	MBAlbumID        string
	MBAlbumArtistID  []string
	MBReleaseGroupID string

	// Derived; see Derive.
	Year  int
	Discs int

	Tracks []*Track
}

// Track is the desired metadata of one track.
type Track struct {
	Title            string
	Artist           string
	Composer         string
	ComposerSort     string
	Disc             int
	Number           int
	Lyrics           string
	MBTrackID        string
	MBReleaseTrackID string
	MBArtistID       []string

	// Derived; see Derive.
	DiscTracks int
}

// TrackTags is one file's tags, as read, used as an import snapshot.
type TrackTags struct {
	Tags map[string][]string
	// Disc, when non-zero, overrides the disc number in the tags. It comes
	// from a CD1/CD2-style subdirectory name.
	Disc int
}

// FromTags builds an album from its files' tags, as for an unmatched
// album whose import snapshot is its source. Album-scoped fields take the
// most common non-empty value across the tracks. Tracks keep the input order; sort
// them with SortTracks.
func FromTags(files []TrackTags) *Album {
	a := &Album{}
	majority := func(name string) string {
		return mostCommon(files, byName[name].Tags)
	}
	a.Album = majority("album")
	a.AlbumArtist = majority("albumartist")
	a.AlbumArtistSort = majority("albumartist_sort")
	a.Genre = majority("genre")
	a.Date = majority("date")
	a.OriginalDate = majority("original_date")
	a.Compilation = ParseBool(majority("compilation"))
	a.MBAlbumID = majority("mb_albumid")
	a.MBReleaseGroupID = majority("mb_releasegroupid")
	if len(files) > 0 {
		a.MBAlbumArtistID = values(files[0].Tags, byName["mb_albumartistid"].Tags)
	}

	for _, f := range files {
		get := func(name string) string {
			return first(f.Tags, byName[name].Tags)
		}
		t := &Track{
			Title:            get("title"),
			Artist:           get("artist"),
			Composer:         get("composer"),
			ComposerSort:     get("composer_sort"),
			Disc:             ParseInt(get("disc")),
			Number:           ParseInt(get("number")),
			Lyrics:           get("lyrics"),
			MBTrackID:        get("mb_trackid"),
			MBReleaseTrackID: get("mb_releasetrackid"),
			MBArtistID:       values(f.Tags, byName["mb_artistid"].Tags),
		}
		if f.Disc != 0 {
			t.Disc = f.Disc
		}
		a.Tracks = append(a.Tracks, t)
	}

	a.Derive()
	return a
}

// Derive recomputes the derived fields from the others: year from date,
// discs as the highest disc number, disc_tracks as the number of tracks on
// each disc, and compilation for Various Artists albums.
func (a *Album) Derive() {
	a.Year = yearOf(a.Date)
	if a.AlbumArtist == VariousArtists {
		a.Compilation = true
	}

	a.Discs = 0
	perDisc := map[int]int{}
	for _, t := range a.Tracks {
		a.Discs = max(a.Discs, t.Disc)
		perDisc[t.Disc]++
	}
	for _, t := range a.Tracks {
		t.DiscTracks = perDisc[t.Disc]
	}
}

// SortTracks orders tracks by disc and then number, keeping input order
// for ties.
func (a *Album) SortTracks() {
	slices.SortStableFunc(a.Tracks, func(x, y *Track) int {
		return cmp.Or(cmp.Compare(x.Disc, y.Disc), cmp.Compare(x.Number, y.Number))
	})
}

// Value formats an album-scoped field for display. Empty means
// absent.
func (a *Album) Value(name string) string {
	switch name {
	case "album":
		return a.Album
	case "albumartist":
		return a.AlbumArtist
	case "albumartist_sort":
		return a.AlbumArtistSort
	case "genre":
		return a.Genre
	case "date":
		return a.Date
	case "year":
		return formatInt(a.Year)
	case "original_date":
		return a.OriginalDate
	case "compilation":
		return strconv.FormatBool(a.Compilation)
	case "discs":
		return formatInt(a.Discs)
	case "mb_albumid":
		return a.MBAlbumID
	case "mb_albumartistid":
		return strings.Join(a.MBAlbumArtistID, "; ")
	case "mb_releasegroupid":
		return a.MBReleaseGroupID
	default:
		return ""
	}
}

// Value formats a track-scoped field for display. Empty means absent.
func (t *Track) Value(name string) string {
	switch name {
	case "title":
		return t.Title
	case "artist":
		return t.Artist
	case "composer":
		return t.Composer
	case "composer_sort":
		return t.ComposerSort
	case "disc":
		return formatInt(t.Disc)
	case "number":
		return formatInt(t.Number)
	case "disc_tracks":
		return formatInt(t.DiscTracks)
	case "lyrics":
		return t.Lyrics
	case "mb_trackid":
		return t.MBTrackID
	case "mb_releasetrackid":
		return t.MBReleaseTrackID
	case "mb_artistid":
		return strings.Join(t.MBArtistID, "; ")
	default:
		return ""
	}
}

// TagValues returns the values of the first of tags present in a file's
// tag map.
func TagValues(fileTags map[string][]string, tags []string) []string {
	return values(fileTags, tags)
}

func values(fileTags map[string][]string, tags []string) []string {
	for _, tag := range tags {
		if v, ok := fileTags[tag]; ok && len(v) > 0 {
			return v
		}
	}
	return nil
}

func first(fileTags map[string][]string, tags []string) string {
	if v := values(fileTags, tags); len(v) > 0 {
		return v[0]
	}
	return ""
}

// mostCommon returns the most frequent non-empty first value across files,
// breaking ties by first appearance.
func mostCommon(files []TrackTags, tags []string) string {
	counts := map[string]int{}
	best := ""
	for _, f := range files {
		v := first(f.Tags, tags)
		if v == "" {
			continue
		}
		counts[v]++
		if counts[v] > counts[best] {
			best = v
		}
	}
	return best
}

// parseInt reads "N" or "N/M" as N. Anything else is 0.
func ParseInt(s string) int {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "/")
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return 0
	}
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
