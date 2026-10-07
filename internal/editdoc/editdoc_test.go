package editdoc

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/meta"
)

// testAlbum is album 7 with tracks 70 and 71, albumartist pinned to
// "Leader" over the tagged "Band", and track 70's title pinned.
func testAlbum() *catalog.Album {
	tags := func(n, title string) meta.TrackTags {
		return meta.TrackTags{Tags: map[string][]string{
			"ALBUM": {"Record"}, "ALBUMARTIST": {"Band"}, "DATE": {"2001"}, "TITLE": {title},
			"ARTIST": {"Band"}, "TRACKNUMBER": {n}, "DISCNUMBER": {"1"},
			"MUSICBRAINZ_TRACKID": {"rec-" + n}, "LYRICS": {"la\nla"},
		}}
	}
	return &catalog.Album{
		Row: dbq.Album{ID: 7},
		Tracks: []*catalog.Track{
			{Row: dbq.Track{ID: 70, Path: "Leader/Record (2001)/01. One.flac"}, Import: tags("1", "One")},
			{Row: dbq.Track{ID: 71, Path: "Leader/Record (2001)/02. Two.flac"}, Import: tags("2", "Two")},
		},
		Pins: []dbq.Pin{
			{AlbumID: 7, Field: "albumartist", Value: "Leader"},
			{AlbumID: 7, TrackID: sql.NullInt64{Int64: 70, Valid: true}, Field: "title", Value: "Uno"},
		},
	}
}

func TestGenerate(t *testing.T) {
	d := Generate(catalog.Policy{}, []*catalog.Album{testAlbum()})
	for _, want := range []string{
		"# turnip edit: change a value to pin it.",
		"[[album]]\n# Leader/Record (2001)\nid = \"a7\"  # read-only\npinned = [\"albumartist\"]\n",
		"albumartist = \"Leader\"\n# upstream: \"Band\"\n",
		"compilation = false\n",
		"  [[album.track]]\n  # 01. One.flac\n  id = \"t70\"  # read-only\n  mb_trackid = \"rec-1\"  # read-only\n  pinned = [\"title\"]\n",
		"  title = \"Uno\"\n  # upstream: \"One\"\n",
		"  disc = 1\n  number = 1\n",
		"  lyrics = \"\"\"\nla\nla\"\"\"\n",
		"  id = \"t71\"  # read-only\n  mb_trackid = \"rec-2\"  # read-only\n  pinned = []\n  title = \"Two\"\n",
	} {
		assert.Contains(t, d.Text, want)
	}

	// The generated document changes nothing.
	res, errs := d.Parse(d.Text)
	assert.Equal(t, 0, len(errs))
	assert.True(t, res.Empty())
	assert.Equal(t, 0, len(res.Warnings))
}

func TestParse(t *testing.T) {
	type pin struct {
		track int64
		field string
		value string
	}
	tests := []struct {
		name string
		// edits are replacements applied to the generated document in
		// order.
		edits  [][2]string
		pins   []pin
		unpins []pin
		errs   []string
		warns  []string
	}{
		{
			name:  "unchanged value keeps pin state",
			edits: [][2]string{{`# upstream: "Band"`, `# a comment`}},
		},
		{
			name:  "changed value pins",
			edits: [][2]string{{`title = "Two"`, `title = "Deux"`}},
			pins:  []pin{{71, "title", "Deux"}},
		},
		{
			name:  "changed pinned value repins",
			edits: [][2]string{{`albumartist = "Leader"`, `albumartist = "Boss"`}},
			pins:  []pin{{0, "albumartist", "Boss"}},
		},
		{
			name:  "empty pins empty",
			edits: [][2]string{{`artist = "Band"` + "\n  composer", `artist = ""` + "\n  composer"}},
			pins:  []pin{{70, "artist", ""}},
		},
		{
			name:  "empty number means absent",
			edits: [][2]string{{"  disc = 1\n  number = 2", "  disc = \"\"\n  number = 2"}},
			pins:  []pin{{71, "disc", ""}},
		},
		{
			name:  "empty flag is false",
			edits: [][2]string{{`compilation = false`, `compilation = ""`}},
		},
		{
			name:  "deleted line changes nothing",
			edits: [][2]string{{`title = "Uno"`, ``}, {`date = "2001"`, ``}},
		},
		{
			name:   "unpin",
			edits:  [][2]string{{`pinned = ["albumartist"]`, `pinned = []`}},
			unpins: []pin{{0, "albumartist", ""}},
		},
		{
			name:   "unpin with the value deleted",
			edits:  [][2]string{{`pinned = ["title"]`, `pinned = []`}, {`title = "Uno"`, ``}},
			unpins: []pin{{70, "title", ""}},
		},
		{
			name:  "unpin plus change rejected",
			edits: [][2]string{{`pinned = ["albumartist"]`, `pinned = []`}, {`albumartist = "Leader"`, `albumartist = "Boss"`}},
			errs:  []string{"album a7: albumartist: change the value or unpin, not both"},
		},
		{
			name:  "deleted pinned line changes nothing",
			edits: [][2]string{{"pinned = [\"albumartist\"]\n", ""}},
		},
		{
			name:  "added name pins the current value",
			edits: [][2]string{{`pinned = ["albumartist"]`, `pinned = ["albumartist", "genre", "date"]`}, {`date = "2001"`, ``}},
			pins:  []pin{{0, "genre", ""}, {0, "date", "2001"}},
		},
		{
			name:  "empty required field rejected",
			edits: [][2]string{{`title = "Two"`, `title = ""`}},
			errs:  []string{"album a7, track t71 (02. Two.flac): title is required; it cannot be empty"},
		},
		{
			name:  "empty required number rejected",
			edits: [][2]string{{"number = 2", `number = ""`}},
			errs:  []string{"track t71 (02. Two.flac): number is required"},
		},
		{
			name:  "album field at track level rejected",
			edits: [][2]string{{"  title = \"Two\"", "  albumartist = \"X\"\n  title = \"Two\""}},
			errs:  []string{"track t71 (02. Two.flac): albumartist is an album field"},
		},
		{
			name:  "track field at album level rejected",
			edits: [][2]string{{`genre = ""`, `genre = ""` + "\ntitle = \"X\""}},
			errs:  []string{"album a7: title is a track field"},
		},
		{
			name:  "album field pinned at track level rejected",
			edits: [][2]string{{`pinned = ["title"]`, `pinned = ["title", "album"]`}},
			errs:  []string{"track t70 (01. One.flac): pinned: album cannot be pinned on a track"},
		},
		{
			name:  "read-only field pinned rejected",
			edits: [][2]string{{`pinned = ["albumartist"]`, `pinned = ["albumartist", "year"]`}},
			errs:  []string{"album a7: pinned: year cannot be pinned on an album"},
		},
		{
			name:  "unknown pinned name rejected",
			edits: [][2]string{{`pinned = ["albumartist"]`, `pinned = ["albumartst"]`}},
			errs:  []string{`album a7: pinned: unknown field "albumartst"`},
		},
		{
			name:  "unknown field rejected",
			edits: [][2]string{{`genre = ""`, "genre = \"\"\nmood = \"happy\""}},
			errs:  []string{`album a7: unknown field "mood"`},
		},
		{
			name:  "type errors rejected",
			edits: [][2]string{{"number = 2", `number = "two"`}, {`compilation = false`, `compilation = 1`}, {`title = "Two"`, `title = 2`}},
			errs: []string{
				"album a7: compilation: must be true or false, not 1",
				`track t71 (02. Two.flac): number: must be a whole number, not "two"`,
				"track t71 (02. Two.flac): title: must be a quoted string, not 2",
			},
		},
		{
			name:  "bad date rejected",
			edits: [][2]string{{`date = "2001"`, `date = "2001-13"`}},
			errs:  []string{`album a7: date: "2001-13" is not a date`},
		},
		{
			name:  "changed read-only lines are ignored with a warning",
			edits: [][2]string{{`mb_trackid = "rec-1"`, `mb_trackid = "other"`}, {`genre = ""`, "genre = \"\"\nyear = 1999"}},
			warns: []string{
				"album a7: year is read-only; change ignored",
				"album a7, track t70 (01. One.flac): mb_trackid is read-only; change ignored",
			},
		},
		{
			name:  "unknown album id rejected",
			edits: [][2]string{{`id = "a7"`, `id = "a8"`}},
			errs:  []string{`unknown album id "a8"`},
		},
		{
			name:  "syntax error",
			edits: [][2]string{{`title = "Two"`, `title = "Two`}},
			errs:  []string{"line "},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := Generate(catalog.Policy{}, []*catalog.Album{testAlbum()})
			text := d.Text
			for _, e := range tt.edits {
				assert.True(t, strings.Contains(text, e[0]), "document lacks %q", e[0])
				text = strings.Replace(text, e[0], e[1], 1)
			}
			res, errs := d.Parse(text)
			if len(tt.errs) > 0 {
				assert.Equal(t, len(tt.errs), len(errs), "%v", errs)
				for i, want := range tt.errs {
					assert.Contains(t, errs[i].Error(), want)
				}
				return
			}
			assert.Equal(t, 0, len(errs), "%v", errs)
			var pins, unpins []pin
			for _, e := range res.Edits {
				for _, p := range e.Pins {
					pins = append(pins, pin{p.TrackID.Int64, p.Field, p.Value})
				}
				for _, p := range e.Unpins {
					unpins = append(unpins, pin{p.TrackID.Int64, p.Field, p.Value})
				}
			}
			assert.Equal(t, tt.pins, pins)
			assert.Equal(t, tt.unpins, unpins)
			assert.Equal(t, tt.warns, res.Warnings)
			assert.Equal(t, len(tt.pins)+len(tt.unpins) == 0, res.Empty())
		})
	}
}

func TestReopen(t *testing.T) {
	text := "title = 1\n"
	once := Reopen(text, []error{errString("first")})
	assert.Equal(t, "# error: first\n#\ntitle = 1\n", once)
	twice := Reopen(once, []error{errString("second"), errString("third")})
	assert.Equal(t, "# error: second\n# error: third\n#\ntitle = 1\n", twice)
	assert.Equal(t, text, Reopen(twice, nil))
}

type errString string

func (e errString) Error() string { return string(e) }
