package review

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/alecthomas/assert/v2"
)

var update = flag.Bool("update", false, "rewrite golden files")

func vals(s ...string) []string { return s }

func TestWordDiff(t *testing.T) {
	tests := []struct {
		old, new       string
		oldM, newM     string
		pairs          int
		noteAt         int
		note           string
		noteOld, noteN string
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
	at, note := codePointNote("Sketches\u2019", "Sketches'")
	assert.Equal(t, 8, at)
	assert.Equal(t, "\u2019 U+2019 becomes ' U+0027", note)

	at, note = codePointNote("Cafe\u0301", "Caf\u00e9")
	assert.Equal(t, 3, at)
	assert.Equal(t, "e U+0065 U+0301 becomes \u00e9 U+00E9", note)

	at, note = codePointNote("a\u200bb", "ab")
	assert.Equal(t, 1, at)
	assert.Equal(t, "U+200B removed", note)

	at, _ = codePointNote("In", "in")
	assert.Equal(t, -1, at, "a visible change needs no note")
}

func mockup() *Album {
	tr := func(pos, from, to string, length, want time.Duration, changes ...Change) Track {
		return Track{Pos: pos, From: from, To: to, Length: length, Want: want, Changes: changes}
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
		Header: "Kind of Blue · Miles Davis · 1997 US · Columbia CK 64935",
		Files:  5,
		From:   "rips/kind-of-blue",
		To:     "Miles Davis/Kind of Blue (1997)",
		Tracks: []Track{
			tr("1", "01 So What.flac", "01. So What.flac", m(9, 22), m(9, 25), with()...),
			tr("2", "02. Freddie Freeloader.flac", "02. Freddie Freeloader.flac", m(9, 46), m(9, 46), with()...),
			tr("3", "03 Blue in Green.flac", "03. Blue in Green.flac", m(5, 37), m(5, 37),
				with(Change{Tag: "TITLE", Old: vals("Blue In Green"), New: vals("Blue in Green"), Reason: ReasonMB})...),
			tr("4", "04 All Blues.flac", "04. All Blues.flac", m(11, 33), m(11, 22),
				with(Change{Tag: "ARTIST", Old: vals("Miles Davis Sextet"), New: vals("Miles Davis"), Reason: ReasonOverride})...),
			tr("5", "05 Flamenco Sketches.flac", "05. Flamenco Sketches.flac", m(9, 26), m(9, 26),
				with(Change{Tag: "TITLE", Old: vals("Flamenco Sketches\u2019"), New: vals("Flamenco Sketches'"), Reason: ReasonMB})...),
		},
		Notes: []string{"ReplayGain: measured for 5 tracks before writing"},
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
		{"missing", &Album{Header: "Gone · Someone · 2001", From: "Someone/Gone (2001)", To: "Someone/Gone (2001)", Missing: true,
			Tracks: []Track{{Pos: "1"}, {Pos: "2"}}}, Options{}},
		{"multi-disc, no rename", &Album{Header: "Two · Band · 2014", Files: 3, From: "Band/Two (2014)", To: "Band/Two (2014)",
			Tracks: []Track{
				{Pos: "1-1", From: "1.01. A.flac", To: "1.01. A.flac", Length: 61 * time.Second},
				{Pos: "1-2", From: "1.02. B.flac", To: "1.02. B.flac", Length: 62 * time.Second},
				{Pos: "2-1", From: "2.01. C.flac", To: "2.01. C.flac", Length: 63 * time.Second,
					Changes: []Change{{Tag: "COMPOSER", Old: vals("Jo"), New: vals("Jo Smith"), Reason: ReasonMB}}},
			}}, Options{}},
		{"long values", longValues(), Options{All: true}},
	}
	for _, c := range cases {
		b.WriteString("== " + c.name + "\n")
		Render(&b, c.album, c.opts)
	}

	golden := filepath.Join("testdata", "screen.golden")
	if *update {
		assert.NoError(t, os.MkdirAll("testdata", 0o755))
		assert.NoError(t, os.WriteFile(golden, []byte(b.String()), 0o644))
	}
	want, err := os.ReadFile(golden)
	assert.NoError(t, err)
	assert.Equal(t, string(want), b.String())
}

func TestColor(t *testing.T) {
	var b strings.Builder
	a := mockup()
	Render(&b, a, Options{Color: true})
	out := b.String()
	assert.Contains(t, out, "Blue \x1b[33mIn\x1b[0m Green")
	assert.Contains(t, out, "\x1b[31mJazz\x1b[0m")
	// Markers stay with color on.
	assert.Contains(t, out, "~~")
	for _, code := range []string{"38;5", "38;2"} {
		assert.NotContains(t, out, code)
	}
}

func TestHasChanges(t *testing.T) {
	a := &Album{From: "a", To: "a", Tracks: []Track{{From: "x", To: "x", Changes: []Change{{Tag: "TITLE", Old: vals("x"), New: vals("x")}}}}}
	assert.False(t, a.HasChanges())
	a.Tracks[0].To = "y"
	assert.True(t, a.HasChanges())
}

// longValues is an album whose values differ only past what fits on a
// line, or on a later line.
func longValues() *Album {
	prefix := strings.Repeat("a", 65)
	return &Album{
		Header: "Long · Band · 2020", From: "Band/Long (2020)", To: "Band/Long (2020)",
		Tracks: []Track{{Pos: "1", From: "1.flac", To: "1.flac", Changes: []Change{
			{Tag: "TITLE", Old: vals(prefix + "OLD"), New: vals(prefix + "NEW"), Reason: ReasonMB},
			{Tag: "COMMENT", Old: vals("first line\nsecond OLD"), New: vals("first line\nsecond NEW"), Reason: ReasonMB},
		}}},
	}
}

func TestLongValues(t *testing.T) {
	long := strings.Repeat("word ", 20)
	accents := strings.Repeat("é", 70)
	tests := []struct {
		name     string
		old, new string
		want     []string
	}{
		{"suffix", strings.Repeat("a", 65) + "OLD", strings.Repeat("a", 65) + "NEW", []string{"aOLD", "aNEW"}},
		{"prefix", "OLD " + long, "NEW " + long, []string{"OLD word", "NEW word"}},
		{"middle", long + "OLD " + long, long + "NEW " + long, []string{"word OLD word", "word NEW word"}},
		{"later line", "one\ntwo\nthree OLD", "one\ntwo\nthree NEW", []string{`one\ntwo\nthree OLD`, `one\ntwo\nthree NEW`}},
		{"carriage return", "one\r\ntwo", "one\ntwo", []string{`one\r\ntwo`, `one\ntwo`}},
		{"multi-byte", accents + "OLD", accents + "NEW", []string{"éOLD", "éNEW"}},
		{"combining", accents + "Cafe\u0301", accents + "Caf\u00e9", []string{"Cafe\u0301", "Caf\u00e9", "U+0301"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b strings.Builder
			a := &Album{From: "a", To: "a", Tracks: []Track{{Pos: "1", From: "1.flac", To: "1.flac",
				Changes: []Change{{Tag: "TITLE", Old: vals(tt.old), New: vals(tt.new), Reason: ReasonMB}}}}}
			Render(&b, a, Options{})
			out := b.String()
			assert.True(t, utf8.ValidString(out))
			for _, w := range tt.want {
				assert.Contains(t, out, w)
			}
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, "TITLE") {
					assert.True(t, width(line) < 2*maxValue+40, line)
				}
			}
		})
	}
}
