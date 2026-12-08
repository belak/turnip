package intent_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/meta"
)

const (
	idA     = "9f86d081884c7d659a2feaa0c55ad015"
	idB     = "60303ae22b998861bce3b28f33eec1be"
	idC     = "fd61a03af4f77d870fc21e05e7e80678"
	release = "7e2d1c3a-0f5b-4d8a-9c1e-2b3a4c5d6e7f"
)

var files = []intent.File{
	{Name: "01. So What.flac", AudioID: idA},
	{Name: "03. Blue in Green.flac", AudioID: idB},
}

func parse(t *testing.T, doc string, fs []intent.File) (*intent.Intent, error) {
	t.Helper()
	return intent.Parse([]byte(doc), fs, meta.TagFields())
}

func TestParseReleased(t *testing.T) {
	in, err := parse(t, `
# a comment
mb_release = "`+release+`"
gain = "track"

[album]
genre = "Jazz"
# albumartist = "Miles Davis"
date = 1959

[track."`+idB+`"]   # 03. Blue in Green.flac
composer = "Bill Evans"
number = 3
lyrics = """
line one
line "two"
"""

[track.`+idA+`]
composer = []
`, files)
	assert.NoError(t, err)
	assert.Equal(t, release, in.Release)
	assert.False(t, in.Local())
	assert.Equal(t, intent.ModeTrack, in.Gain)
	assert.Equal(t, intent.Mode(""), in.Art)
	assert.Equal(t, meta.Layer{"genre": {"Jazz"}, "date": {"1959"}}, in.Album)
	assert.Equal(t, 0, len(in.Warnings))

	e, ok := in.Entry(1)
	assert.True(t, ok)
	assert.Equal(t, idB, e.Key)
	assert.Equal(t, meta.Layer{"composer": {"Bill Evans"}, "number": {"3"}, "lyrics": {"line one\nline \"two\"\n"}}, e.Fields)
	assert.Equal(t, meta.Layer{"composer": {}}, in.Track(0))
}

func TestParseAlbumSettings(t *testing.T) {
	in, err := parse(t, "mb_release = \"\"\nfeatured_artists = \"none\"\nduration_tolerance = \"10s\"\n", files)
	assert.NoError(t, err)
	assert.Equal(t, "none", in.FeaturedArtists)
	assert.True(t, in.Tolerance != nil && *in.Tolerance == 10*time.Second)

	// "0s" is a setting, not an absent key.
	in, err = parse(t, "mb_release = \"\"\nduration_tolerance = \"0s\"\n", files)
	assert.NoError(t, err)
	assert.True(t, in.Tolerance != nil && *in.Tolerance == 0)

	in, err = parse(t, "mb_release = \"\"\n", files)
	assert.NoError(t, err)
	assert.Equal(t, "", in.FeaturedArtists)
	assert.True(t, in.Tolerance == nil)
}

func TestParseClearsRequiredIsError(t *testing.T) {
	_, err := parse(t, `mb_release = ""
[track."`+idA+`"]
title = []
`, files)
	assertProblems(t, err, `[track."`+idA+`"] (01. So What.flac): title cannot be empty`)
}

func TestEffective(t *testing.T) {
	in, err := parse(t, `mb_release = "`+release+`"
[album]
genre = "Jazz"
composer = "Miles Davis"
[track."`+idB+`"]
composer = "Bill Evans"
artist = []
`, files)
	assert.NoError(t, err)
	base := meta.Values{"title": {"Blue in Green"}, "artist": {"Miles Davis"}, "composer": {"MB"}}
	assert.Equal(t, meta.Values{"title": {"Blue in Green"}, "genre": {"Jazz"}, "composer": {"Bill Evans"}}, meta.Resolve(base, in.Track(1), in.Album))
	assert.Equal(t, meta.Values{"title": {"Blue in Green"}, "artist": {"Miles Davis"}, "genre": {"Jazz"}, "composer": {"Miles Davis"}}, meta.Resolve(base, in.Track(0), in.Album))
}

func TestParseLocalSparse(t *testing.T) {
	in, err := parse(t, `mb_release = ""`, files)
	assert.NoError(t, err)
	assert.True(t, in.Local())
	assert.Equal(t, 0, len(in.Entries))
	assert.Equal(t, meta.Values{}, meta.Resolve(nil, in.Track(0), in.Album))
}

func TestParseSharedAudio(t *testing.T) {
	dup := []intent.File{
		{Name: "01. Silence.flac", AudioID: idA},
		{Name: "02. Song.flac", AudioID: idB},
		{Name: "03. Silence.flac", AudioID: idA},
	}
	in, err := parse(t, `mb_release = ""
[track."`+idA+`"]   # 1. Silence, 3. Silence
genre = "Silence"
`, dup)
	assert.NoError(t, err)
	assert.Equal(t, meta.Layer{"genre": {"Silence"}}, in.Track(0))
	assert.Equal(t, meta.Layer{"genre": {"Silence"}}, in.Track(2), "one table for every file with the audio")
	assert.Zero(t, in.Track(1))
}

func TestParseOrphans(t *testing.T) {
	// An empty table for audio that matches no file is ignored.
	in, err := parse(t, `mb_release = ""
[track."`+idC+`"]   # 05. Gone.flac
`, files)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(in.Entries))
	assert.Equal(t, 0, len(in.Entries[0].Files))

	_, err = parse(t, `mb_release = ""
[track."`+idC+`"]   # 05. Gone.flac
title = "Gone"
`, files)
	assertProblems(t, err, "entry for audio "+idC+" matches no file; was it re-ripped? Delete the entry or change its key")
}

func TestParseWarnings(t *testing.T) {
	in, err := parse(t, `mb_release = ""
[album]
genre = "Jazz"
artist = "X"
[track."`+idA+`"]
genre = "Bop"
[track."`+idB+`"]
genre = []
artist = "Y"
`, files)
	assert.NoError(t, err)
	assert.Equal(t, []string{"[album] genre is set on every track, so it applies to none"}, in.Warnings)
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want []string
	}{
		{
			name: "bad toml",
			doc:  "mb_release = \n",
			want: []string{"line 1, column 14: "},
		},
		{
			name: "missing mb_release",
			doc:  "[album]\n",
			want: []string{"mb_release is missing; set mb_release, or run turnip tag --local"},
		},
		{
			name: "mb_release not a string",
			doc:  "mb_release = 5\n",
			want: []string{"mb_release must be a string"},
		},
		{
			name: "mb_release not an ID",
			doc:  `mb_release = "https://musicbrainz.org/release/` + release + `"`,
			want: []string{`mb_release "https://musicbrainz.org/release/` + release + `" is not a MusicBrainz release ID`},
		},
		{
			name: "unknown top-level key and bad modes",
			doc:  "mb_release = \"\"\ngian = \"track\"\ngain = \"tracks\"\nart = 1\n",
			want: []string{`unknown key "gian"`, `gain must be "album" or "track"`, `art must be "album" or "track"`},
		},
		{
			name: "bad featured_artists and duration_tolerance",
			doc:  "mb_release = \"\"\nfeatured_artists = \"album\"\nduration_tolerance = \"soon\"\n",
			want: []string{
				`duration_tolerance must be a duration such as "3s"`,
				`featured_artists must be "artist", "title", or "none"`,
			},
		},
		{
			name: "negative duration_tolerance",
			doc:  "mb_release = \"\"\nduration_tolerance = \"-1s\"\n",
			want: []string{"duration_tolerance must not be negative"},
		},
		{
			name: "field problems",
			doc: `mb_release = ""
[album]
genr = "x"
mb_albumid = "x"
year = 1959
rg_track_gain = "x"
date = "August 1959"
compilation = "yes"
number = -1
disc = ""
original_date = false
title = "a\nb"
`,
			want: []string{
				`[album]: compilation: want true, or [] to clear`,
				`[album]: disc: want a positive number, or [] to clear`,
				`[album]: original_date: want a date as "YYYY", "YYYY-MM", or "YYYY-MM-DD", or [] to clear`,
				`[album]: date: want a date as "YYYY", "YYYY-MM", or "YYYY-MM-DD", or [] to clear`,
				`[album]: unknown field "genr"`,
				`[album]: mb_albumid cannot be set in turnip.toml`,
				`[album]: number: want a number, or [] to clear`,
				`[album]: rg_track_gain cannot be set in turnip.toml`,
				`[album]: title: must be one line`,
				`[album]: year cannot be set in turnip.toml`,
			},
		},
		{
			name: "bad key",
			doc:  "mb_release = \"\"\n[track.\"01. So What.flac\"]\ntitle = \"x\"\n",
			want: []string{`[track."01. So What.flac"]: "01. So What.flac" is not an audio identity (32 lowercase hex digits)`},
		},
		{
			name: "track problems name the comment",
			doc:  "mb_release = \"\"\n[track.\"" + idB + "\"]  # 03. Blue in Green.flac\nalbum = []\n",
			want: []string{`[track."` + idB + `"] (03. Blue in Green.flac): album cannot be empty`},
		},
		{
			name: "path fields",
			doc:  "mb_release = \"\"\n[album]\npath.year = 2000\npath.number = 1\npath.titel = \"x\"\npath.title = \"\"\n",
			want: []string{
				"[album]: path.number cannot be set; path overrides text fields such as album and title",
				"[album]: unknown field path.titel",
				"[album]: path.title: want a non-empty string on one line",
				"[album]: path.year cannot be set; path overrides text fields such as album and title",
			},
		},
		{
			name: "per-track fields under [album]",
			doc:  "mb_release = \"\"\n[album]\ntitle = \"x\"\nnumber = 1\nartist = \"ok\"\npath.title = \"y\"\n",
			want: []string{
				"[album]: title differs by track; set it in each track's table",
				"[album]: number differs by track; set it in each track's table",
				"[album]: path.title differs by track; set it in each track's table",
			},
		},
		{
			name: "path not a table",
			doc:  "mb_release = \"\"\n[album]\npath = \"x\"\n",
			want: []string{`[album]: path must be a table, such as path.title = "..."`},
		},
		{
			name: "path for audio no file has",
			doc:  "mb_release = \"\"\n[track.\"" + idC + "\"]\npath.title = \"x\"\n",
			want: []string{"entry for audio " + idC + " matches no file; was it re-ripped? Delete the entry or change its key"},
		},
		{
			name: "array on a single-valued field",
			doc:  "mb_release = \"\"\n[album]\ngenre = [\"Jazz\", \"Bop\"]\n",
			want: []string{`[album]: genre: holds one value, not a list; [] clears it`},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := parse(t, c.doc, files)
			assertProblems(t, err, c.want...)
		})
	}
}

func TestParsePath(t *testing.T) {
	in, err := parse(t, `mb_release = "`+release+`"
[album]
genre = "Jazz"
path.album = "Cross"

[track."`+idB+`"]
path.title = "Blackstar"
path.album = "Other"
`, files)
	assert.NoError(t, err)
	assert.Equal(t, meta.Layer{"genre": {"Jazz"}}, in.Album)
	assert.Equal(t, meta.Layer{"album": {"Cross"}}, in.AlbumPath)
	assert.Equal(t, meta.Layer{}, in.Track(1), "path values are not tag values")
	assert.Equal(t, []meta.Layer{
		{"album": {"Cross"}},
		{"album": {"Other"}, "title": {"Blackstar"}},
	}, in.PathLayers(2))

	var none *intent.Intent
	assert.Equal(t, nil, none.PathLayers(2))
}

func TestParseFieldsNotWritten(t *testing.T) {
	_, err := intent.Parse([]byte("mb_release = \"\"\n[album]\ngenre = \"Jazz\"\n"), files, []string{"album", "albumartist", "title"})
	assertProblems(t, err, "[album]: genre is not in tags.fields, so turnip never writes it")
}

func TestParseClears(t *testing.T) {
	in, err := parse(t, `mb_release = ""
[album]
genre = []
date = []
disc = []
compilation = []
`, files)
	assert.NoError(t, err)
	for _, name := range []string{"genre", "date", "disc", "compilation"} {
		v, ok := in.Album.Lookup(name)
		assert.True(t, ok, name)
		assert.Equal(t, 0, len(v), name)
	}
}

// assertProblems checks that err is an *intent.Error with exactly want, in
// any order. A want ending in ": " matches by prefix.
func assertProblems(t *testing.T, err error, want ...string) {
	t.Helper()
	var ie *intent.Error
	if !errors.As(err, &ie) {
		t.Fatalf("want *intent.Error, got %v", err)
	}
	assert.Equal(t, len(want), len(ie.Problems), "%q", ie.Problems)
	for _, w := range want {
		found := false
		for _, p := range ie.Problems {
			if p == w || (strings.HasSuffix(w, ": ") && strings.HasPrefix(p, w)) {
				found = true
			}
		}
		assert.True(t, found, "missing %q in %q", w, ie.Problems)
	}
}

// TestParseOnlyEmptyListsClear checks that [] is the only clear: an empty
// string, 0, or false is an error, not a silent clear.
func TestParseOnlyEmptyListsClear(t *testing.T) {
	_, err := parse(t, "mb_release = \"\"\n[album]\ncompilation = false\ndate = \"\"\n[track.\""+idA+"\"]\nnumber = \"0\"\ngenre = \"\"\n", files)
	assertProblems(t, err,
		`[album]: compilation: want true, or [] to clear`,
		`[album]: date: want a date as "YYYY", "YYYY-MM", or "YYYY-MM-DD", or [] to clear`,
		`[track."`+idA+`"] (01. So What.flac): number: want a number, or [] to clear`,
		`[track."`+idA+`"] (01. So What.flac): genre: want a non-empty string, or [] to clear`,
	)
}

func TestParsePregapNumber(t *testing.T) {
	in, err := parse(t, "mb_release = \"\"\n[track.\""+idA+"\"]\nnumber = 0\n[album]\ndisc = 0\n", files)
	assertProblems(t, err, `[album]: disc: want a positive number, or [] to clear`)
	assert.Zero(t, in)
	in, err = parse(t, "mb_release = \"\"\n[track.\""+idA+"\"]\nnumber = 0\n", files)
	assert.NoError(t, err)
	assert.Equal(t, meta.Layer{"number": {"0"}}, in.Track(0))
}
