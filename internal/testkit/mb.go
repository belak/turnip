package testkit

import (
	"context"
	"fmt"
	"strconv"

	"github.com/belak/turnip/internal/mb"
)

// MBID returns test release ID n.
func MBID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

// Credit is an artist credit for name.
func Credit(name string) []mb.Credit {
	return []mb.Credit{{Name: name, Artist: mb.Artist{ID: "artist-" + name, Name: name, SortName: name}}}
}

// ReleaseOpts describes a release for Release. Zero fields take defaults.
// Tracks are 400 ms long, as the generated audio is, titled "Track N"
// unless Titles gives one.
type ReleaseOpts struct {
	Title, Artist string
	// Date is the release date, FirstDate its release group's, and Label
	// the catalog number.
	Date, FirstDate, Label string
	// Tracks is the track count, taken from Titles when that is longer.
	Tracks int
	Titles []string
	// Pregap adds a hidden track 0 titled "Hidden".
	Pregap bool
}

// Release builds release n: one CD with the options' tracks, whose IDs are
// rt-<n>-<position> for release tracks and rec-<position> for recordings.
func Release(n int, o ReleaseOpts) *mb.Release {
	def := func(s *string, v string) {
		if *s == "" {
			*s = v
		}
	}
	def(&o.Title, "Album")
	def(&o.Artist, "Artist")
	def(&o.Date, "2000")
	def(&o.FirstDate, "1999")
	def(&o.Label, "CAT-"+strconv.Itoa(n))
	o.Tracks = max(o.Tracks, len(o.Titles))
	if o.Tracks == 0 {
		o.Tracks = 2
	}
	r := &mb.Release{
		ID: MBID(n), Title: o.Title, Date: o.Date, Country: "US", Status: "Official",
		ArtistCredit: Credit(o.Artist),
		ReleaseGroup: mb.ReleaseGroup{ID: fmt.Sprintf("10000000-0000-4000-8000-%012d", n), Title: o.Title, FirstReleaseDate: o.FirstDate},
		LabelInfo:    []mb.LabelInfo{{CatalogNumber: o.Label}},
	}
	track := func(p int, title string) mb.Track {
		length := 400
		return mb.Track{
			ID: fmt.Sprintf("rt-%d-%d", n, p), Position: p, Number: strconv.Itoa(p), Title: title, Length: &length,
			ArtistCredit: Credit(o.Artist),
			Recording:    mb.Recording{ID: fmt.Sprintf("rec-%d", p), Title: title},
		}
	}
	m := mb.Medium{Position: 1, Format: "CD", TrackCount: o.Tracks}
	for p := 1; p <= o.Tracks; p++ {
		title := fmt.Sprintf("Track %d", p)
		if p <= len(o.Titles) {
			title = o.Titles[p-1]
		}
		m.Tracks = append(m.Tracks, track(p, title))
	}
	if o.Pregap {
		hidden := track(0, "Hidden")
		m.Pregap = &hidden
	}
	r.Media = []mb.Medium{m}
	return r
}

// NoCoverArt is a Cover Art Archive with no images for any release.
type NoCoverArt struct{}

// CoverArtIndex lists no images.
func (NoCoverArt) CoverArtIndex(context.Context, string) ([]mb.CoverImage, []byte, error) {
	return nil, []byte(`{"images":[]}`), nil
}

// CoverArtImage returns nothing.
func (NoCoverArt) CoverArtImage(context.Context, string) ([]byte, error) { return nil, nil }
