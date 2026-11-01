package editdoc

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/meta"
)

var update = flag.Bool("update", false, "rewrite golden files")

func v(kv ...string) meta.Values {
	out := meta.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = append(out[kv[i]], kv[i+1])
	}
	return out
}

func kindOfBlue() Album {
	mbAlbum := []string{"album", "Kind of Blue", "albumartist", "Miles Davis", "date", "1997", "original_date", "1959-08-17"}
	track := func(n, title, composer string) Track {
		mb := v(append(mbAlbum, "title", title, "number", strings.TrimLeft(n, "0"), "disc", "1", "composer", composer, "mb_trackid", "rec-"+n)...)
		return Track{File: n + ". " + title + ".flac", Values: mb.Clone(), MB: mb}
	}
	a := Album{
		Path:    "Miles Davis/Kind of Blue (1997)",
		Release: "7e2d1c3a-0000-4000-8000-000000000001",
		Tracks: []Track{
			track("01", "So What", "Miles Davis"),
			track("03", "Blue in Green", "Miles Davis; Bill Evans"),
		},
	}
	for i := range a.Tracks {
		a.Tracks[i].Values.Set("genre", "Jazz")
	}
	a.Tracks[1].Values.Set("composer", "Bill Evans")
	a.Tracks[0].Rip = v("comment", "x", "artist", "Miles Davis Sextet", "genre", "Modal Jazz")
	a.Tracks[1].Rip = v("composer", "Bill Evans, Miles Davis", "genre", "Modal Jazz")
	return a
}

func local() Album {
	return Album{Path: "Unknown Artist/Unknown Album (0000)", Tracks: []Track{
		{File: "01. a.flac", Values: v("title", "A \"quoted\" one", "number", "1", "compilation", "1")},
	}}
}

func TestRenderGolden(t *testing.T) {
	doc := Render([]Album{kindOfBlue(), local()}, nil) + "== with errors\n" + Render([]Album{local()}, []string{"line 3: bad", "unknown field \"x\""})
	golden := filepath.Join("testdata", "doc.golden")
	if *update {
		assert.NoError(t, os.MkdirAll("testdata", 0o755))
		assert.NoError(t, os.WriteFile(golden, []byte(doc), 0o644))
	}
	want, err := os.ReadFile(golden)
	assert.NoError(t, err)
	assert.Equal(t, string(want), doc)
}

func TestRoundTrip(t *testing.T) {
	albums := []Album{kindOfBlue(), local()}
	res, errs := Parse(Render(albums, nil), albums)
	assert.Equal(t, 0, len(errs), "%v", errs)
	for i, a := range albums {
		assert.Equal(t, a.Release, res[i].Release)
		for j, tr := range a.Tracks {
			assert.Equal(t, tr.Values, res[i].Want[j])
		}
	}
}

func TestParseEdits(t *testing.T) {
	a := kindOfBlue()
	doc := Render([]Album{a}, nil)
	edit := func(pairs ...string) string {
		out := doc
		for i := 0; i+1 < len(pairs); i += 2 {
			assert.Contains(t, out, pairs[i])
			out = strings.Replace(out, pairs[i], pairs[i+1], 1)
		}
		return out
	}

	t.Run("album field sets every track", func(t *testing.T) {
		res, errs := Parse(edit(`album         = "Kind of Blue"`, `album = "KoB"`), []Album{a})
		assert.Equal(t, 0, len(errs), "%v", errs)
		assert.Equal(t, "KoB", res[0].Want[0].Get("album"))
		assert.Equal(t, "KoB", res[0].Want[1].Get("album"))
	})
	t.Run("deleting a field returns to MusicBrainz", func(t *testing.T) {
		res, errs := Parse(edit(`genre         = "Jazz"`, ``, `composer = "Bill Evans"`, ``), []Album{a})
		assert.Equal(t, 0, len(errs), "%v", errs)
		assert.Equal(t, "", res[0].Want[0].Get("genre"))
		assert.Equal(t, a.Tracks[1].MB["composer"], res[0].Want[1]["composer"])
		assert.Equal(t, "rec-01", res[0].Want[0].Get("mb_trackid"), "fields not shown are kept")
	})
	t.Run("empty clears and a track can differ", func(t *testing.T) {
		res, errs := Parse(edit(`title    = "So What"`, `title = ""`, `number   = 1`, `number = 7`), []Album{a})
		assert.Equal(t, 0, len(errs), "%v", errs)
		_, has := res[0].Want[0]["title"]
		assert.False(t, has)
		assert.Equal(t, "7", res[0].Want[0].Get("number"))
	})
	t.Run("release", func(t *testing.T) {
		res, errs := Parse(edit(a.Release, "https://musicbrainz.org/release/x"), []Album{a})
		assert.Equal(t, 0, len(errs), "%v", errs)
		assert.Equal(t, "https://musicbrainz.org/release/x", res[0].Release)
	})
	t.Run("uncommented rip value", func(t *testing.T) {
		out := edit(`# artist   = "Miles Davis Sextet"`, `artist = "Miles Davis Sextet"`)
		res, errs := Parse(out, []Album{a})
		assert.Equal(t, 0, len(errs), "%v", errs)
		assert.Equal(t, "Miles Davis Sextet", res[0].Want[0].Get("artist"))
	})

	t.Run("rip value under an existing field", func(t *testing.T) {
		assert.Contains(t, doc, "\ncomposer = \"Bill Evans\"              # MB: \"Miles Davis; Bill Evans\"\n"+
			"# from the rip: \"Bill Evans, Miles Davis\"; to keep it, replace the value above\n")
		assert.Contains(t, doc, "\n# from the rip: \"Modal Jazz\"; to keep it, replace the value above\n")
		out := edit(
			`composer = "Bill Evans"`, `composer = "Bill Evans, Miles Davis"`,
			`genre         = "Jazz"`, `genre = "Modal Jazz"`,
		)
		res, errs := Parse(out, []Album{a})
		assert.Equal(t, 0, len(errs), "%v", errs)
		assert.Equal(t, "Bill Evans, Miles Davis", res[0].Want[1].Get("composer"))
		assert.Equal(t, "Modal Jazz", res[0].Want[0].Get("genre"))
		assert.Equal(t, "Modal Jazz", res[0].Want[1].Get("genre"))
	})

	for name, tt := range map[string]struct{ doc, want string }{
		"bad toml":      {edit(`album         = "Kind of Blue"`, `album = "Kind`), "line "},
		"unknown field": {edit(`genre         = "Jazz"`, `mood = "blue"`), `unknown field "mood"`},
		"read-only":     {edit(`"Miles Davis/Kind of Blue (1997)"`, `"x"`), "path is read-only"},
		"file":          {edit(`"01. So What.flac"`, `"01.flac"`), `no track "01.flac"`},
		"type":          {edit(`album         = "Kind of Blue"`, `album = 3`), "album: want a string"},
		"number":        {edit(`number   = 1`, `number = "one"`), "want a number"},
		"not editable":  {edit(`genre         = "Jazz"`, `mb_albumid = "x"`), `unknown field "mb_albumid"`},
		"duplicate key": {edit(`composer = "Bill Evans"`, "composer = \"a\"\ncomposer = \"b\""), `, column 1: toml: key composer is already defined`},
	} {
		t.Run(name, func(t *testing.T) {
			_, errs := Parse(tt.doc, []Album{a})
			assert.True(t, len(errs) > 0)
			assert.Contains(t, strings.Join(errs, "\n"), tt.want)
		})
	}
}

func TestStripErrors(t *testing.T) {
	albums := []Album{local()}
	clean := Render(albums, nil)
	assert.Equal(t, clean, StripErrors(Render(albums, []string{"a", "b"})))
	assert.Equal(t, clean, StripErrors(clean))
}
