package review

import (
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/testkit"
)

func vals(s ...string) []string { return s }

func TestWordDiff(t *testing.T) {
	tests := []struct {
		old, new   string
		oldM, newM string
		pairs      int
	}{
		{old: "Blue In Green", new: "Blue in Green", oldM: " ~ ", newM: " ~ ", pairs: 1},
		{old: "So What", new: "So What (Live)", oldM: "  ", newM: "  +", pairs: 0},
		{old: "Take Five Live", new: "Take Five", oldM: "  -", newM: "  ", pairs: 0},
		{old: "a b c", new: "x y", oldM: "~~-", newM: "~~", pairs: 2},
	}
	for _, tt := range tests {
		ow, nw := words(tt.old), words(tt.new)
		om, nm, pairs := wordDiff(ow, nw)
		assert.Equal(t, tt.oldM, string(om), tt.old)
		assert.Equal(t, tt.newM, string(nm), tt.new)
		assert.Equal(t, tt.pairs, len(pairs))
	}
}

func TestCodePointNote(t *testing.T) {
	assert.Equal(t, "\u2019 U+2019 becomes ' U+0027", codePointNote("Sketches\u2019", "Sketches'"))
	assert.Equal(t, "e U+0065 U+0301 becomes \u00e9 U+00E9", codePointNote("Cafe\u0301", "Caf\u00e9"))
	assert.Equal(t, "U+200B removed", codePointNote("a\u200bb", "ab"))
	assert.Equal(t, "", codePointNote("In", "in"), "a visible change needs no note")
}

func mockup() *Album {
	tr := func(from, to string, length, want time.Duration, changes ...Change) Track {
		return Track{From: from, To: to, Length: length, Want: want, Changes: changes}
	}
	every := []Change{
		{Tag: "ALBUMARTIST", Old: vals("Miles Davis Sextet"), New: vals("Miles Davis"), Reason: ReasonMB},
		{Tag: "ORIGINALDATE", New: vals("1959-08-17"), Reason: ReasonMB},
		{Tag: "ALBUM", Old: vals("Kind of Blue"), New: vals("Kind of Blue"), Reason: ReasonMB},
		{Tag: "COMMENT", Old: vals("EAC V1.6 from 23. March 2021, 10:00:00 with a long tail that is cut"), Reason: ReasonRemoved},
		{Tag: "GENRE", Old: vals("Jazz"), Reason: ReasonRemoved, Flag: LostFlag},
	}
	with := func(cs ...Change) []Change { return append(append([]Change(nil), every...), cs...) }
	m := func(min, sec int) time.Duration {
		return time.Duration(min)*time.Minute + time.Duration(sec)*time.Second
	}
	return &Album{
		Header:    "Kind of Blue | Miles Davis | 1997 US | Columbia CK 64935",
		From:      "rips/kind-of-blue",
		To:        "Miles Davis/Kind of Blue (1997)",
		Tolerance: 3 * time.Second,
		Tracks: []Track{
			tr("01 So What.flac", "01. So What.flac", m(9, 22), m(9, 25), with()...),
			tr("02. Freddie Freeloader.flac", "02. Freddie Freeloader.flac", m(9, 46), m(9, 46), with()...),
			tr("03 Blue in Green.flac", "03. Blue in Green.flac", m(5, 37), m(5, 37),
				with(Change{Tag: "TITLE", Old: vals("Blue In Green"), New: vals("Blue in Green"), Reason: ReasonMB})...),
			tr("04 All Blues.flac", "04. All Blues.flac", m(11, 33), m(11, 22),
				with(Change{Tag: "ARTIST", Old: vals("Miles Davis Sextet"), New: vals("Miles Davis"), Reason: ReasonOverride})...),
			tr("05 Flamenco Sketches.flac", "05. Flamenco Sketches.flac", m(9, 26), m(9, 26),
				with(Change{Tag: "TITLE", Old: vals("Flamenco Sketches\u2019"), New: vals("Flamenco Sketches'"), Reason: ReasonMB})...),
		},
		Steps: []Step{
			{Phase: "measure", Action: "replaygain for 5 tracks (album)"},
			{Phase: "write", Action: "5 files: tags, replaygain"},
			{Phase: "move", Action: "album to Miles Davis/Kind of Blue (1997)/", Lines: []string{"with: rip.log"}},
		},
	}
}

func TestRenderGolden(t *testing.T) {
	var b strings.Builder
	cases := []struct {
		name  string
		album *Album
		opts  Options
	}{
		{"changes", mockup(), Options{}},
		{"show all", mockup(), Options{All: true}},
		{"errors, warnings, and sections", &Album{
			Header: "Gone | Someone | 2001", From: "Someone/Gone (2001)", To: "Someone/Gone (2001)",
			Lines:    []string{"release  00000000-0000-4000-8000-000000000001 (refreshed from MusicBrainz)"},
			Errors:   []string{"02.flac maps to no track on the release"},
			Warnings: []string{"[album] genre is set on every track, so it applies to none"},
			Tracks:   []Track{{From: "01.flac", To: "01.flac"}, {From: "02.flac", To: "02.flac"}},
			Sections: []Section{{Title: "OVERRIDES", Lines: []string{"kept     composer = \"Bill Evans\" on 1"}}},
		}, Options{}},
		{"list unchanged", &Album{Header: "Gone | Someone | 2001", From: "rip", To: "rip", ListUnchanged: true,
			Tracks: []Track{
				{From: "01.flac", To: "01.flac", Changes: []Change{
					{Tag: "ALBUM", Old: vals("Gone"), New: vals("Gone"), Reason: ReasonOverride},
					{Tag: "ALBUMARTIST", Old: vals("Someone"), New: vals("Someone"), Reason: ReasonMB},
					{Tag: "GENRE", Old: vals("Jazz"), New: vals("Jazz"), Reason: ReasonMB},
					{Tag: "MUSICBRAINZ_ALBUMID", Old: vals("x"), New: vals("x"), Reason: ReasonMB, Detail: true},
					{Tag: "TITLE", Old: vals("One"), New: vals("One"), Reason: ReasonMB},
					{Tag: "ARTIST", Old: vals("Someone"), New: vals("Someone"), Reason: ReasonMB},
					{Tag: "TRACKNUMBER", Old: vals("1"), New: vals("1"), Reason: ReasonMB},
				}},
				{From: "02.flac", To: "02.flac", Changes: []Change{
					{Tag: "ALBUM", Old: vals("Gone"), New: vals("Gone"), Reason: ReasonOverride},
					{Tag: "ALBUMARTIST", Old: vals("Someone"), New: vals("Someone"), Reason: ReasonMB},
					{Tag: "GENRE", Old: vals("Jazz"), New: vals("Jazz"), Reason: ReasonMB},
					{Tag: "MUSICBRAINZ_ALBUMID", Old: vals("x"), New: vals("x"), Reason: ReasonMB, Detail: true},
					{Tag: "TITLE", Old: vals("Two"), New: vals("Two"), Reason: ReasonMB},
					{Tag: "ARTIST", Old: vals("Guest"), New: vals("Guest"), Reason: ReasonMB},
					{Tag: "TRACKNUMBER", Old: vals("2"), New: vals("2"), Reason: ReasonMB},
				}},
			}}, Options{}},
		{"multi-disc, no rename", &Album{Header: "Two | Band | 2014", From: "Band/Two (2014)", To: "Band/Two (2014)",
			Tracks: []Track{
				{From: "1.01. A.flac", To: "1.01. A.flac", Length: 61 * time.Second},
				{From: "1.02. B.flac", To: "1.02. B.flac", Length: 62 * time.Second},
				{From: "2.01. C.flac", To: "2.01. C.flac", Length: 63 * time.Second,
					Changes: []Change{{Tag: "COMPOSER", Old: vals("Jo"), New: vals("Jo Smith"), Reason: ReasonMB}}},
			}}, Options{}},
	}
	for _, c := range cases {
		b.WriteString("== " + c.name + "\n")
		Render(&b, c.album, c.opts)
	}

	testkit.Golden(t, "screen.golden", b.String())
}

func TestColor(t *testing.T) {
	var b strings.Builder
	a := mockup()
	Render(&b, a, Options{Color: true})
	out := b.String()
	assert.Contains(t, out, "Blue \x1b[33mIn\x1b[0m Green")
	assert.Contains(t, out, "\x1b[31mJazz\x1b[0m")
	assert.Contains(t, out, "\x1b[1mTRACKS\x1b[0m", "section titles are bold")
	for _, code := range []string{"38;5", "38;2"} {
		assert.NotContains(t, out, code)
	}
}

// TestChangedValuesInFull checks that a change past the cut, or on a later
// line, is in view: changed values are shown whole, unchanged ones cut.
func TestChangedValuesInFull(t *testing.T) {
	long := strings.Repeat("word ", 15)
	a := &Album{From: "a", To: "a", Tracks: []Track{{From: "01.flac", To: "01.flac", Changes: []Change{
		{Tag: "TITLE", Old: vals(long + "old end"), New: vals(long + "new end"), Reason: ReasonMB},
		{Tag: "LYRICS", Old: vals("one\ntwo"), New: vals("one\nthree"), Reason: ReasonOverride},
		{Tag: "COMMENT", Old: vals(long + "same"), New: vals(long + "same"), Reason: ReasonMB},
	}}}}
	var b strings.Builder
	Render(&b, a, Options{All: true})
	out := b.String()
	assert.Contains(t, out, "old end")
	assert.Contains(t, out, "new end")
	assert.Contains(t, out, `one\nthree`)
	assert.NotContains(t, out, "same", "an unchanged value is still cut")
}
