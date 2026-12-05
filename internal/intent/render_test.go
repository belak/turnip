package intent_test

import (
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/testkit"
)

var releasedComments = []string{"1. So What", "3. Blue in Green", "4. All Blues"}

var releasedFiles = []intent.File{
	{Name: "01. So What.flac", AudioID: idA},
	{Name: "03. Blue in Green.flac", AudioID: idB},
	{Name: "04. All Blues.flac", AudioID: idC},
}

type goldenDoc struct {
	name  string
	doc   intent.Doc
	files []intent.File
}

func goldenDocs() []goldenDoc {
	skeleton := intent.Released(release, releasedFiles, releasedComments, meta.TagFields())

	overrides := intent.Released(release, releasedFiles, releasedComments, meta.TagFields())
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
	}, []string{"1. Intro", "2. Song", "9. Intro (reprise)"}, meta.TagFields())
	sharedReleased := intent.Released(release, dupFiles, []string{"1. Intro", "2. Song", "9. Intro (reprise)"}, meta.TagFields())

	bucketFiles := []intent.File{{Name: "Into the AM Weekend Mix.flac", AudioID: idA}}
	bucket := intent.Local(bucketFiles, []meta.Values{{"title": {"Into the AM Weekend Mix"}, "albumartist": {"OVERWERK"}, "artist": {"OVERWERK"}}}, []string{"Into the AM Weekend Mix"}, meta.TagFields())
	bucket.Gain, bucket.Art = intent.ModeTrack, intent.ModeTrack
	bucket.Album = meta.Layer{"album": {"[Non-Album Tracks]"}, "albumartist": {"OVERWERK"}, "date": {}}

	short := intent.Released(release, releasedFiles[:1], releasedComments[:1], []string{"title", "album", "albumartist"})

	return []goldenDoc{
		{name: "released skeleton", doc: skeleton, files: releasedFiles},
		{name: "released with overrides and a sparse table set", doc: overrides, files: releasedFiles},
		{name: "local with shared audio and differing dates", doc: local, files: dupFiles},
		{name: "released with shared audio", doc: sharedReleased, files: dupFiles},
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
	testkit.Golden(t, "render.golden", b.String())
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

// TestAppend adds tables to a file's end, where Parse reads them as any
// other, and leaves the text alone without any.
func TestAppend(t *testing.T) {
	text := []byte("mb_release = \"\"\n\n[album]\nalbum = \"Into the AM\"")
	assert.Equal(t, text, intent.Append(text, meta.TagFields(), nil))

	got := intent.Append(text, meta.TagFields(), []intent.Table{
		{Key: idA, Comment: "1. Intro", Set: meta.Layer{"title": {"Intro"}, "number": {"1"}}},
		{Key: idB, Comment: "Song", Set: meta.Layer{"title": {"Song"}}},
	})
	assert.Equal(t, "mb_release = \"\"\n\n[album]\nalbum = \"Into the AM\"\n"+
		"\n# files with no table; delete any you don't want\n"+
		"[track.\""+idA+"\"]   # 1. Intro\ntitle  = \"Intro\"\nnumber = 1\n"+
		"\n[track.\""+idB+"\"]   # Song\ntitle = \"Song\"\n", string(got))

	files := []intent.File{{Name: "01 Intro.flac", AudioID: idA}, {Name: "Song.flac", AudioID: idB}}
	in, err := intent.Parse(got, files, meta.TagFields())
	assert.NoError(t, err)
	assert.Equal(t, 2, len(in.Entries))
}
