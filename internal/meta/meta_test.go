package meta

import (
	"os"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/mb"
)

func TestRegistryMatchesSpec(t *testing.T) {
	type row struct {
		typ      Type
		editable bool
		required bool
		album    bool
	}
	want := map[string]row{
		"album":             {String, true, true, true},
		"albumartist":       {String, true, true, true},
		"albumartist_sort":  {String, true, false, true},
		"genre":             {String, true, false, true},
		"date":              {Date, true, false, true},
		"year":              {Int, false, false, true},
		"original_date":     {Date, true, false, true},
		"compilation":       {Bool, true, false, true},
		"discs":             {Int, false, false, true},
		"mb_albumid":        {MBID, false, false, true},
		"mb_albumartistid":  {MBIDList, false, false, true},
		"mb_releasegroupid": {MBID, false, false, true},
		"cover":             {Image, false, false, true},
		"title":             {String, true, true, false},
		"artist":            {String, true, false, false},
		"composer":          {String, true, false, false},
		"composer_sort":     {String, true, false, false},
		"disc":              {Int, true, false, false},
		"number":            {Int, true, false, false},
		"disc_tracks":       {Int, false, false, false},
		"lyrics":            {String, true, false, false},
		"comment":           {String, true, false, false},
		"mb_trackid":        {MBID, false, false, false},
		"mb_releasetrackid": {MBID, false, false, false},
		"mb_artistid":       {MBIDList, false, false, false},
		"rg_track_gain":     {Analysis, false, false, false},
		"rg_track_peak":     {Analysis, false, false, false},
		"rg_album_gain":     {Analysis, false, false, false},
		"rg_album_peak":     {Analysis, false, false, false},
	}

	got := map[string]row{}
	for _, f := range Fields() {
		_, dup := got[f.Name]
		assert.False(t, dup, "duplicate field %s", f.Name)
		got[f.Name] = row{f.Type, f.Editable, f.Required, f.Album}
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
			got, ok := ForTag(tag)
			assert.True(t, ok)
			assert.Equal(t, f.Name, got.Name)
		}
	}
	_, ok := ForTag("ENCODER")
	assert.False(t, ok)
}

func tags(kv ...string) map[string][]string {
	m := map[string][]string{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = append(m[kv[i]], kv[i+1])
	}
	return m
}

func TestFromTags(t *testing.T) {
	v := FromTags(tags("ALBUM", "Kind of Blue", "ALBUMARTIST", "Miles Davis", "DATE", "1959-08-17",
		"TITLE", "So What", "ARTIST", "Miles Davis", "TRACKNUMBER", "1/5", "DISCNUMBER", "01",
		"MUSICBRAINZ_ARTISTID", "a", "MUSICBRAINZ_ARTISTID", "b", "GENRE", "Jazz",
		"COMPILATION", "0", "YEAR", "1959", "REPLAYGAIN_TRACK_GAIN", "-1 dB", "COMMENT", "EAC"))
	assert.Equal(t, Values{
		"album":       {"Kind of Blue"},
		"albumartist": {"Miles Davis"},
		"date":        {"1959-08-17"},
		"title":       {"So What"},
		"artist":      {"Miles Davis"},
		"number":      {"1"},
		"disc":        {"1"},
		"mb_artistid": {"a", "b"},
		"genre":       {"Jazz"},
		"comment":     {"EAC"},
	}, v)

	assert.Equal(t, "1", FromTags(tags("ALBUMARTIST", "Various Artists")).Get("compilation"))
	assert.Equal(t, "", FromTags(tags("ALBUMARTIST", "various artists")).Get("compilation"))
	assert.Equal(t, "1", FromTags(tags("COMPILATION", "1")).Get("compilation"))
}

func TestDerive(t *testing.T) {
	tracks := []Values{
		{"date": {"1959-08-17"}, "disc": {"1"}, "number": {"1"}},
		{"date": {"19x9"}, "disc": {"2"}, "number": {"1"}},
		{"disc": {"2"}, "number": {"2"}},
	}
	got := Derive(tracks, 0)
	assert.Equal(t, "1959", got[0].Get("year"))
	assert.Equal(t, "", got[1].Get("year"))
	assert.Equal(t, []string{"2", "2", "2"}, []string{got[0].Get("discs"), got[1].Get("discs"), got[2].Get("discs")})
	assert.Equal(t, []string{"1", "2", "2"}, []string{got[0].Get("disc_tracks"), got[1].Get("disc_tracks"), got[2].Get("disc_tracks")})
	assert.Equal(t, "", tracks[0].Get("year"), "input is not modified")

	assert.Equal(t, "3", Derive([]Values{{"disc": {"1"}}}, 3)[0].Get("discs"))
}

func TestTagFallback(t *testing.T) {
	tests := []struct {
		name string
		tags map[string][]string
		want string
	}{
		{"lyrics", tags("LYRICS", "a"), "a"},
		{"unsynced lyrics only", tags("UNSYNCEDLYRICS", "b"), "b"},
		{"lyrics preferred", tags("UNSYNCEDLYRICS", "b", "LYRICS", "a"), "a"},
		{"neither", tags("TITLE", "x"), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, FromTags(tt.tags).Get("lyrics"))
		})
	}
}

func TestTags(t *testing.T) {
	v := Derive([]Values{{
		"album": {"Kind of Blue"}, "title": {"So What"}, "number": {"1"}, "disc": {"1"},
		"compilation": {"1"}, "lyrics": {"words"}, "date": {"1959"}, "mb_artistid": {"a", "b"},
	}}, 0)[0]
	assert.Equal(t, map[string][]string{
		"ALBUM": {"Kind of Blue"}, "TITLE": {"So What"}, "TRACKNUMBER": {"1"}, "DISCNUMBER": {"1"},
		"COMPILATION": {"1"}, "LYRICS": {"words"}, "DATE": {"1959"}, "MUSICBRAINZ_ARTISTID": {"a", "b"},
		"DISCTOTAL": {"1"}, "TRACKTOTAL": {"1"},
	}, Tags(v))
	assert.Equal(t, map[string][]string{}, Tags(Values{"compilation": {"0"}}))
}

func TestFromRelease(t *testing.T) {
	data, err := os.ReadFile("../mb/testdata/release.json")
	assert.NoError(t, err)
	r, err := mb.Decode(data)
	assert.NoError(t, err)
	refs := r.Tracks()

	v, ok := FromRelease(r, refs[0].Track.ID, "")
	assert.True(t, ok)
	assert.Equal(t, r.Title, v.Get("album"))
	assert.Equal(t, r.ID, v.Get("mb_albumid"))
	assert.Equal(t, refs[0].Track.Title, v.Get("title"))
	assert.Equal(t, refs[0].Track.ID, v.Get("mb_releasetrackid"))
	assert.Equal(t, "1", v.Get("number"))

	_, ok = FromRelease(r, "nope", "")
	assert.False(t, ok)
}

// TestFromReleaseFeatured moves a featured artist into the title, or drops
// it, when asked, keeping both artists' IDs.
func TestFromReleaseFeatured(t *testing.T) {
	r := &mb.Release{ID: "r", ArtistCredit: []mb.Credit{{Name: "A", Artist: mb.Artist{ID: "a", Name: "A"}}}, Media: []mb.Medium{{
		Position: 1, Tracks: []mb.Track{{ID: "t", Position: 1, Title: "Flicker", ArtistCredit: []mb.Credit{
			{Name: "A", JoinPhrase: " feat. ", Artist: mb.Artist{ID: "a", Name: "A"}},
			{Name: "B", Artist: mb.Artist{ID: "b", Name: "B"}},
		}}},
	}}}
	v, _ := FromRelease(r, "t", FeaturedInArtist)
	assert.Equal(t, "Flicker", v.Get("title"))
	assert.Equal(t, "A feat. B", v.Get("artist"))

	v, _ = FromRelease(r, "t", FeaturedInTitle)
	assert.Equal(t, "Flicker (feat. B)", v.Get("title"))
	assert.Equal(t, "A", v.Get("artist"))
	assert.Equal(t, []string{"a", "b"}, v["mb_artistid"])

	v, _ = FromRelease(r, "t", FeaturedNone)
	assert.Equal(t, "Flicker", v.Get("title"))
	assert.Equal(t, "A", v.Get("artist"))
	assert.Equal(t, []string{"a", "b"}, v["mb_artistid"])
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
