package intent_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/meta"
)

var update = flag.Bool("update", false, "rewrite golden files")

func releaseBase() []meta.Values {
	album := meta.Values{
		"album": {"Kind of Blue"}, "albumartist": {"Miles Davis"}, "albumartist_sort": {"Davis, Miles"},
		"date": {"1997"}, "original_date": {"1959-08-17"},
	}
	track := func(n, title, composer string) meta.Values {
		v := album.Clone()
		v.Set("title", title)
		v.Set("artist", "Miles Davis")
		v.Set("composer", composer)
		v.Set("disc", "1")
		v.Set("number", n)
		return v
	}
	return []meta.Values{
		track("1", "So What", "Miles Davis"),
		track("3", "Blue in Green", "Miles Davis"),
		track("4", "All Blues", "Miles Davis"),
	}
}

var releasedFiles = []intent.File{
	{Name: "01. So What.flac", AudioID: idA},
	{Name: "03. Blue in Green.flac", AudioID: idB},
	{Name: "04. All Blues.flac", AudioID: idC},
}

// released is the document tag writes when it creates turnip.toml on a
// released album: a table for every file, nothing set.
func released(release string, files []intent.File, base []meta.Values, fields []string) intent.Doc {
	d := intent.Doc{Release: release, Fields: fields, Album: meta.Layer{}, Base: base}
	for i, key := range intent.Keys(files) {
		d.Tables = append(d.Tables, intent.Table{Key: key, Comment: files[i].Name, Set: meta.Layer{}, Base: base[i]})
	}
	return d
}

type goldenDoc struct {
	name  string
	doc   intent.Doc
	files []intent.File
}

func goldenDocs() []goldenDoc {
	skeleton := released(release, releasedFiles, releaseBase(), meta.TagFields())

	overrides := released(release, releasedFiles, releaseBase(), meta.TagFields())
	overrides.Album = meta.Layer{"genre": {"Jazz"}, "artist": {"Miles Davis Sextet"}}
	overrides.Tables[1].Set = meta.Layer{"composer": {"Bill Evans"}, "date": {"1958"}}
	overrides.Tables[2].Set = meta.Layer{"lyrics": {"First line\nSecond \"line\"\n"}, "artist": {}}
	overrides.Tables = overrides.Tables[1:]

	dupFiles := []intent.File{
		{Name: "01. Intro.flac", AudioID: idA},
		{Name: "02. Song.flac", AudioID: idB},
		{Name: "09. Intro (reprise).flac", AudioID: idA},
	}
	local := intent.Local(dupFiles, []meta.Values{
		{"album": {"Into the AM"}, "albumartist": {"OVERWERK"}, "date": {"2015"}, "title": {"Intro"}, "number": {"1"}, "artist": {"OVERWERK"}},
		{"album": {"Into the AM"}, "albumartist": {"OVERWERK"}, "date": {"2016"}, "title": {"Song"}, "number": {"2"}, "artist": {"OVERWERK"}},
		{"album": {"Into the AM"}, "albumartist": {"OVERWERK"}, "date": {"2015"}, "title": {"Intro (reprise)"}, "number": {"9"}, "artist": {"OVERWERK"}, "mb_trackid": {"x"}},
	}, meta.TagFields())

	bucketFiles := []intent.File{{Name: "Into the AM Weekend Mix.flac", AudioID: idA}}
	bucket := intent.Local(bucketFiles, []meta.Values{{"title": {"Into the AM Weekend Mix"}, "albumartist": {"OVERWERK"}, "artist": {"OVERWERK"}}}, meta.TagFields())
	bucket.Gain, bucket.Art = intent.ModeTrack, intent.ModeTrack
	bucket.Album = meta.Layer{"album": {"[Non-Album Tracks]"}, "albumartist": {"OVERWERK"}, "date": {}}

	short := released(release, releasedFiles[:1], releaseBase()[:1], []string{"title", "album", "albumartist"})

	return []goldenDoc{
		{name: "released skeleton", doc: skeleton, files: releasedFiles},
		{name: "released with overrides and a sparse table set", doc: overrides, files: releasedFiles},
		{name: "local with shared audio and differing dates", doc: local, files: dupFiles},
		{name: "non-album bucket", doc: bucket, files: bucketFiles},
		{name: "short tags.fields in its own order", doc: short, files: releasedFiles[:1]},
	}
}

func TestRenderGolden(t *testing.T) {
	var b strings.Builder
	for _, g := range goldenDocs() {
		b.WriteString("=== " + g.name + "\n")
		b.Write(intent.Render(g.doc))
		b.WriteString("\n")
	}
	golden := filepath.Join("testdata", "render.golden")
	if *update {
		assert.NoError(t, os.MkdirAll("testdata", 0o755))
		assert.NoError(t, os.WriteFile(golden, []byte(b.String()), 0o644))
	}
	want, err := os.ReadFile(golden)
	assert.NoError(t, err)
	assert.Equal(t, string(want), b.String())
}

// TestRenderRoundTrip checks that what Render writes, Parse reads back as
// the same values.
func TestRenderRoundTrip(t *testing.T) {
	for _, g := range goldenDocs() {
		t.Run(g.name, func(t *testing.T) {
			text := intent.Render(g.doc)
			in, err := intent.Parse(text, g.files, g.doc.Fields)
			assert.NoError(t, err, "%s", text)
			assert.Equal(t, g.doc.Release, in.Release)
			assert.Equal(t, g.doc.Gain, in.Gain)
			assert.Equal(t, g.doc.Art, in.Art)
			assert.Equal(t, written(g.doc.Album, g.doc.Fields), in.Album)
			assert.Equal(t, len(g.doc.Tables), len(in.Entries))
			for _, tbl := range g.doc.Tables {
				i := indexOf(t, in, tbl.Key)
				assert.Equal(t, tbl.Comment, in.Entries[i].Comment)
				assert.Equal(t, written(tbl.Set, g.doc.Fields), in.Entries[i].Fields)
			}
		})
	}
}

// written returns the part of a layer Render writes: editable fields in
// fields, with nil clears as empty lists.
func written(l meta.Layer, fields []string) meta.Layer {
	out := meta.Layer{}
	for _, name := range fields {
		f, _ := meta.Lookup(name)
		if v, ok := l.Lookup(name); ok && f.Editable {
			if v == nil {
				v = []string{}
			}
			out[name] = v
		}
	}
	return out
}

func indexOf(t *testing.T, in *intent.Intent, key string) int {
	t.Helper()
	for i, e := range in.Entries {
		if e.Key == key {
			return i
		}
	}
	t.Fatalf("no entry %q", key)
	return -1
}

func TestKeys(t *testing.T) {
	got := intent.Keys([]intent.File{
		{Name: "a.flac", AudioID: idA},
		{Name: "b.flac", AudioID: idB},
		{Name: "c.flac", AudioID: idA},
	})
	assert.Equal(t, []string{idA + ":a.flac", idB, idA + ":c.flac"}, got)
}
