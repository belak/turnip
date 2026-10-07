package meta

import (
	"testing"

	"github.com/alecthomas/assert/v2"
)

func TestRegistryMatchesSpec(t *testing.T) {
	type row struct {
		scope    Scope
		typ      Type
		editable bool
		required bool
	}
	want := map[string]row{
		"album":             {AlbumScope, String, true, true},
		"albumartist":       {AlbumScope, String, true, true},
		"albumartist_sort":  {AlbumScope, String, true, false},
		"genre":             {AlbumScope, String, true, false},
		"date":              {AlbumScope, Date, true, false},
		"year":              {AlbumScope, Int, false, false},
		"original_date":     {AlbumScope, Date, true, false},
		"compilation":       {AlbumScope, Bool, true, false},
		"discs":             {AlbumScope, Int, false, false},
		"mb_albumid":        {AlbumScope, MBID, false, false},
		"mb_albumartistid":  {AlbumScope, MBIDList, false, false},
		"mb_releasegroupid": {AlbumScope, MBID, false, false},
		"cover":             {AlbumScope, Image, false, false},
		"title":             {TrackScope, String, true, true},
		"artist":            {TrackScope, String, true, false},
		"composer":          {TrackScope, String, true, false},
		"composer_sort":     {TrackScope, String, true, false},
		"disc":              {TrackScope, Int, true, false},
		"number":            {TrackScope, Int, true, true},
		"disc_tracks":       {TrackScope, Int, false, false},
		"lyrics":            {TrackScope, String, true, false},
		"mb_trackid":        {TrackScope, MBID, false, false},
		"mb_releasetrackid": {TrackScope, MBID, false, false},
		"mb_artistid":       {TrackScope, MBIDList, false, false},
		"rg_track_gain":     {TrackScope, Analysis, false, false},
		"rg_track_peak":     {TrackScope, Analysis, false, false},
		"rg_album_gain":     {TrackScope, Analysis, false, false},
		"rg_album_peak":     {TrackScope, Analysis, false, false},
	}

	got := map[string]row{}
	for _, f := range Fields() {
		_, dup := got[f.Name]
		assert.False(t, dup, "duplicate field %s", f.Name)
		got[f.Name] = row{f.Scope, f.Type, f.Editable, f.Required}
		if f.Derived {
			assert.False(t, f.Editable, "derived field %s is editable", f.Name)
		}
	}
	assert.Equal(t, want, got)
}

func TestTagsAreUnique(t *testing.T) {
	seen := map[string]string{}
	for _, f := range Fields() {
		for _, tag := range f.Tags {
			other, dup := seen[tag]
			assert.False(t, dup, "tag %s on both %s and %s", tag, other, f.Name)
			seen[tag] = f.Name
			assert.True(t, IsKeptTag(tag))
		}
	}
	assert.False(t, IsKeptTag("ENCODER"))
	assert.False(t, IsKeptTag("YEAR"))
}

func tags(kv ...string) TrackTags {
	m := map[string][]string{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = append(m[kv[i]], kv[i+1])
	}
	return TrackTags{Tags: m}
}

func TestFromTags(t *testing.T) {
	a := FromTags([]TrackTags{
		tags("ALBUM", "Kind of Blue", "ALBUMARTIST", "Miles Davis", "DATE", "1959-08-17",
			"TITLE", "So What", "ARTIST", "Miles Davis", "TRACKNUMBER", "1/5", "DISCNUMBER", "1",
			"MUSICBRAINZ_ARTISTID", "a", "MUSICBRAINZ_ARTISTID", "b", "GENRE", "Jazz"),
		tags("ALBUM", "Kind of Blue", "ALBUMARTIST", "Miles Davis",
			"TITLE", "Freddie Freeloader", "TRACKNUMBER", "2", "DISCNUMBER", "1/1"),
		tags("ALBUM", "Kind Of Blue", "TITLE", "Blue in Green", "TRACKNUMBER", "3"),
	})

	assert.Equal(t, "Kind of Blue", a.Album)
	assert.Equal(t, "Miles Davis", a.AlbumArtist)
	assert.Equal(t, "Jazz", a.Genre)
	assert.Equal(t, "1959-08-17", a.Date)
	assert.Equal(t, 1959, a.Year)
	assert.Equal(t, 1, a.Discs)
	assert.False(t, a.Compilation)
	assert.Equal(t, 3, len(a.Tracks))
	assert.Equal(t, 1, a.Tracks[0].Number)
	assert.Equal(t, []string{"a", "b"}, a.Tracks[0].MBArtistID)
	assert.Equal(t, 1, a.Tracks[1].Disc)
	assert.Equal(t, 0, a.Tracks[2].Disc)
	assert.Equal(t, 2, a.Tracks[0].DiscTracks)
	assert.Equal(t, 1, a.Tracks[2].DiscTracks)
}

func TestDerive(t *testing.T) {
	withDisc := func(f TrackTags, disc int) TrackTags {
		f.Disc = disc
		return f
	}

	tests := []struct {
		name        string
		files       []TrackTags
		year        int
		discs       int
		compilation bool
		discTracks  []int
		trackDiscs  []int
	}{
		{
			name:       "date gives year",
			files:      []TrackTags{tags("DATE", "1959-08-17")},
			year:       1959,
			discTracks: []int{1},
			trackDiscs: []int{0},
		},
		{
			name:       "unparseable date",
			files:      []TrackTags{tags("DATE", "19x9")},
			discTracks: []int{1},
			trackDiscs: []int{0},
		},
		{
			name:        "various artists is a compilation",
			files:       []TrackTags{tags("ALBUMARTIST", "Various Artists")},
			compilation: true,
			discTracks:  []int{1},
			trackDiscs:  []int{0},
		},
		{
			name:       "various artists match is exact and case-sensitive",
			files:      []TrackTags{tags("ALBUMARTIST", "various artists")},
			discTracks: []int{1},
			trackDiscs: []int{0},
		},
		{
			name:       "various artists substring is not a compilation",
			files:      []TrackTags{tags("ALBUMARTIST", "Various Artists & Friends")},
			discTracks: []int{1},
			trackDiscs: []int{0},
		},
		{
			name:        "compilation tag",
			files:       []TrackTags{tags("ALBUMARTIST", "X", "COMPILATION", "1")},
			compilation: true,
			discTracks:  []int{1},
			trackDiscs:  []int{0},
		},
		{
			name: "multi-disc",
			files: []TrackTags{
				tags("DISCNUMBER", "1", "TRACKNUMBER", "1"),
				tags("DISCNUMBER", "2", "TRACKNUMBER", "1"),
				tags("DISCNUMBER", "2/2", "TRACKNUMBER", "2"),
			},
			discs:      2,
			discTracks: []int{1, 2, 2},
			trackDiscs: []int{1, 2, 2},
		},
		{
			name:       "disc from directory overrides tag",
			files:      []TrackTags{withDisc(tags("DISCNUMBER", "1"), 2)},
			discs:      2,
			discTracks: []int{1},
			trackDiscs: []int{2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := FromTags(tt.files)
			assert.Equal(t, tt.year, a.Year)
			assert.Equal(t, tt.discs, a.Discs)
			assert.Equal(t, tt.compilation, a.Compilation)
			var discTracks, trackDiscs []int
			for _, tr := range a.Tracks {
				discTracks = append(discTracks, tr.DiscTracks)
				trackDiscs = append(trackDiscs, tr.Disc)
			}
			assert.Equal(t, tt.discTracks, discTracks)
			assert.Equal(t, tt.trackDiscs, trackDiscs)
		})
	}
}

func TestTagFallback(t *testing.T) {
	tests := []struct {
		name  string
		files []TrackTags
		want  string
	}{
		{"lyrics", []TrackTags{tags("LYRICS", "a")}, "a"},
		{"unsynced lyrics only", []TrackTags{tags("UNSYNCEDLYRICS", "b")}, "b"},
		{"lyrics preferred", []TrackTags{tags("UNSYNCEDLYRICS", "b", "LYRICS", "a")}, "a"},
		{"neither", []TrackTags{tags("TITLE", "x")}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, FromTags(tt.files).Tracks[0].Lyrics)
		})
	}
}

func TestSortTracks(t *testing.T) {
	a := FromTags([]TrackTags{
		tags("DISCNUMBER", "2", "TRACKNUMBER", "1", "TITLE", "c"),
		tags("DISCNUMBER", "1", "TRACKNUMBER", "2", "TITLE", "b"),
		tags("DISCNUMBER", "1", "TRACKNUMBER", "1", "TITLE", "a"),
	})
	a.SortTracks()
	assert.Equal(t, []string{"a", "b", "c"}, []string{a.Tracks[0].Title, a.Tracks[1].Title, a.Tracks[2].Title})
}

func TestParseInt(t *testing.T) {
	tests := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"3", 3},
		{" 03 ", 3},
		{"3/12", 3},
		{"x", 0},
		{"-1", 0},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			assert.Equal(t, tt.want, ParseInt(tt.in))
		})
	}
}

func TestParseBool(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"1", true},
		{"true", true},
		{"Yes", true},
		{"0", false},
		{"", false},
		{"no", false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			assert.Equal(t, tt.want, ParseBool(tt.in))
		})
	}
}
