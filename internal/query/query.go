// Package query compiles and evaluates album queries: Expr boolean
// expressions over each album's desired metadata and catalog facts.
package query

import (
	"fmt"
	"reflect"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"

	"github.com/belak/turnip/internal/meta"
)

// Help documents the query environment for --help.
const Help = `QUERY is an Expr boolean expression evaluated per album over desired
metadata. Album fields: album, albumartist, albumartist_sort, genre, date,
year, original_date, compilation, discs, mb_albumid, mb_albumartistid,
mb_releasegroupid. Catalog fields: matched, added, has_art, path (the album
directory relative to the master root). tracks is a list with title,
artist, composer, composer_sort, disc, number, disc_tracks, lyrics,
mb_trackid, mb_releasetrackid, mb_artistid, and path. Examples:
  'albumartist contains "Doyle" && year >= 2015'
  'any(tracks, .title matches "(?i)allegro")'
  'path startsWith "Jonathan Doyle/"'
  '!matched'`

// Album is the environment a query sees for one album.
type Album struct {
	Album            string   `expr:"album"`
	AlbumArtist      string   `expr:"albumartist"`
	AlbumArtistSort  string   `expr:"albumartist_sort"`
	Genre            string   `expr:"genre"`
	Date             string   `expr:"date"`
	Year             int      `expr:"year"`
	OriginalDate     string   `expr:"original_date"`
	Compilation      bool     `expr:"compilation"`
	Discs            int      `expr:"discs"`
	MBAlbumID        string   `expr:"mb_albumid"`
	MBAlbumArtistID  []string `expr:"mb_albumartistid"`
	MBReleaseGroupID string   `expr:"mb_releasegroupid"`

	Matched bool    `expr:"matched"`
	Added   string  `expr:"added"`
	HasArt  bool    `expr:"has_art"`
	Path    string  `expr:"path"`
	Tracks  []Track `expr:"tracks"`
}

// Track is one track in the query environment.
type Track struct {
	Title            string   `expr:"title"`
	Artist           string   `expr:"artist"`
	Composer         string   `expr:"composer"`
	ComposerSort     string   `expr:"composer_sort"`
	Disc             int      `expr:"disc"`
	Number           int      `expr:"number"`
	DiscTracks       int      `expr:"disc_tracks"`
	Lyrics           string   `expr:"lyrics"`
	MBTrackID        string   `expr:"mb_trackid"`
	MBReleaseTrackID string   `expr:"mb_releasetrackid"`
	MBArtistID       []string `expr:"mb_artistid"`
	Path             string   `expr:"path"`
}

// Facts are the catalog fields of an album.
type Facts struct {
	Matched bool
	Added   string
	HasArt  bool
	// Path is the album directory; TrackPaths each track's path, aligned
	// with the metadata's tracks.
	Path       string
	TrackPaths []string
}

// Env builds an album's query environment.
func Env(m *meta.Album, f Facts) Album {
	env := Album{
		Album: m.Album, AlbumArtist: m.AlbumArtist, AlbumArtistSort: m.AlbumArtistSort,
		Genre: m.Genre, Date: m.Date, Year: m.Year, OriginalDate: m.OriginalDate,
		Compilation: m.Compilation, Discs: m.Discs, MBAlbumID: m.MBAlbumID,
		MBAlbumArtistID: m.MBAlbumArtistID, MBReleaseGroupID: m.MBReleaseGroupID,
		Matched: f.Matched, Added: f.Added, HasArt: f.HasArt, Path: f.Path,
	}
	for i, t := range m.Tracks {
		tr := Track{
			Title: t.Title, Artist: t.Artist, Composer: t.Composer, ComposerSort: t.ComposerSort,
			Disc: t.Disc, Number: t.Number, DiscTracks: t.DiscTracks, Lyrics: t.Lyrics,
			MBTrackID: t.MBTrackID, MBReleaseTrackID: t.MBReleaseTrackID, MBArtistID: t.MBArtistID,
		}
		if i < len(f.TrackPaths) {
			tr.Path = f.TrackPaths[i]
		}
		env.Tracks = append(env.Tracks, tr)
	}
	return env
}

// Query is a compiled album query.
type Query struct {
	prog *vm.Program
}

// Compile compiles a query against the typed environment, so unknown
// fields fail here.
func Compile(src string) (*Query, error) {
	prog, err := expr.Compile(src, expr.Env(Album{}), expr.AsKind(reflect.Bool))
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	return &Query{prog: prog}, nil
}

// Match evaluates the query for one album.
func (q *Query) Match(env Album) (bool, error) {
	out, err := expr.Run(q.prog, env)
	if err != nil {
		return false, fmt.Errorf("query: %w", err)
	}
	return out.(bool), nil
}
