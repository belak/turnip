package paths

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/meta"
)

var update = flag.Bool("update", false, "rewrite golden files")

func defaultRenderer(t *testing.T) *Renderer {
	t.Helper()
	r, err := New(config.Default().Paths)
	assert.NoError(t, err)
	return r
}

// album builds a derived album. Each track is "disc.number title // artist";
// the artist defaults to the albumartist.
func album(albumartist, title, date string, tracks ...string) *meta.Album {
	a := &meta.Album{Album: title, AlbumArtist: albumartist, Date: date}
	for _, spec := range tracks {
		var disc, number int
		pos, rest, _ := strings.Cut(spec, " ")
		_, _ = fmt.Sscanf(pos, "%d.%d", &disc, &number)
		trackTitle, artist, ok := strings.Cut(rest, " // ")
		if !ok {
			artist = albumartist
		}
		a.Tracks = append(a.Tracks, &meta.Track{Disc: disc, Number: number, Title: trackTitle, Artist: artist})
	}
	a.Derive()
	return a
}

type goldenCase struct {
	name    string
	album   *meta.Album
	edition string
}

func goldenCases() []goldenCase {
	comp := album("Various Artists", "Swing Sampler", "2015",
		"1.1 Shout // The Glenn Crytzer Orchestra",
		"1.2 Stomp // Jonathan Doyle Sextet",
		"1.3 Blues // Count Basie")
	compFlag := album("Bob's Label", "Label Sampler", "2010", "1.1 One // Greg Ruby Quartet")
	compFlag.Compilation = true

	cases := []goldenCase{
		{name: "single disc", album: album("Miles Davis", "Kind of Blue", "1959-08-17",
			"1.1 So What", "1.2 Freddie Freeloader", "1.10 Track Ten")},
		{name: "no disc numbers", album: album("Miles Davis", "Kind of Blue", "1959",
			"0.1 So What")},
		{name: "multi-disc", album: album("Glenn Crytzer", "Two Discs", "2014",
			"1.1 First", "1.2 Second", "2.1 Third")},
		{name: "compilation with aliased track artists", album: comp},
		{name: "compilation flag without Various Artists", album: compFlag},
		{name: "Various Artists without MusicBrainz", album: album("Various Artists", "Tagged Only", "",
			"1.1 Song // Someone")},
		{name: "missing year", album: album("Artist", "Undated", "", "1.1 Song")},
		{name: "existing aunique suffix", album: album("Artist", "Same Title", "2014", "1.1 Song"), edition: " [2014]"},
		{name: "same title other edition", album: album("Artist", "Same Title", "2014", "1.1 Song"), edition: " [Deluxe]"},
	}

	// Every artist alias, in order, plus near misses.
	for _, artist := range []string{
		"Jacob Zimmerman", "The Jacob Zimmerman Quintet",
		"Glenn Crytzer", "THE GLENN CRYTZER ORCHESTRA", "Glenn Crytzer and His Syncopators",
		"Jonathan Doyle", "The Jonathan Doyle Sextet",
		"Greg Ruby", "The Greg Ruby Quartet",
		"The Spirit of Kansas City Meets Chicago",
		"The Oxblood Melodians",
		"Jonathan Stout and His Campus Five featuring Hilary Alexander",
		"Jonathan Stout and his Campus Five",
		"The Oxblood Melodians & Friends",
		"Spirit of Kansas City Meets Chicago",
		"Mr. Glenn Crytzer",
	} {
		cases = append(cases, goldenCase{
			name:  "alias: " + artist,
			album: album(artist, "Album", "2020", "1.1 Song"),
		})
	}

	// Every replace rule, ported and built in.
	for _, title := range []string{
		"Don\u2019t \u2018Quote\u2019 Me",
		"Say \u201cHello\u201d",
		"The Fed Hop :: Extras",
		"Op. 67: I. Allegro",
		"Op. 67 : II. Andante",
		"Time:Out",
		"What? <Why> *Who* |Pipe|",
		`A "Straight" Quote`,
		`AC/DC \ Back`,
		".Hidden",
		"Trailing.",
		"Tab\there\x01",
		"Trailing Space   ",
		"   Leading Space",
		"-Dash",
		"Ellipsis...",
	} {
		cases = append(cases, goldenCase{
			name:  "replace: " + fmt.Sprintf("%q", title),
			album: album(title, title, "2020", "1.1 "+title),
		})
	}

	cases = append(cases,
		goldenCase{name: "unicode NFC", album: album("Cafe\u0301", "Sin\u0303o", "2020", "1.1 Re\u0301sume\u0301")},
		goldenCase{name: "case collision", album: album("Artist", "Album", "2020", "1.1 Intro", "1.1 INTRO")},
		goldenCase{name: "unicode case collision", album: album("Artist", "Album", "2020", "1.1 Stra\u00dfe", "1.1 STRASSE")},
		goldenCase{name: "empty albumartist", album: album("", "Album", "2020", "1.1 Song")},
		goldenCase{name: "component at 200 bytes", album: album("Artist", "Album", "2020",
			"1.1 "+strings.Repeat("a", 200-len("01. ")-len(".flac")))},
		goldenCase{name: "component over 200 bytes", album: album("Artist", "Album", "2020",
			"1.1 "+strings.Repeat("a", 200-len("01. ")-len(".flac")+1))},
		goldenCase{name: "multibyte component over 200 bytes", album: album("Artist", "Album", "2020",
			"1.1 "+strings.Repeat("\u00e9", 96))},
		goldenCase{name: "path at 240 characters", album: album(strings.Repeat("b", 100), strings.Repeat("c", 100-len(" (2020)")), "2020",
			"1.1 "+strings.Repeat("d", 240-202-len("01. ")-len(".flac")))},
		goldenCase{name: "path over 240 characters", album: album(strings.Repeat("b", 100), strings.Repeat("c", 100-len(" (2020)")), "2020",
			"1.1 "+strings.Repeat("d", 240-202-len("01. ")-len(".flac")+1))},
	)
	return cases
}

func TestGolden(t *testing.T) {
	r := defaultRenderer(t)

	var b strings.Builder
	for _, c := range goldenCases() {
		fmt.Fprintf(&b, "== %s\n", c.name)
		out := r.Album(c.album, c.edition, ".flac")
		for i, p := range out.Tracks {
			if err := out.TrackErrs[i]; err != nil {
				fmt.Fprintf(&b, "error: %v\n", err)
				continue
			}
			fmt.Fprintf(&b, "%s\n", p)
		}
		for _, err := range out.Errs {
			fmt.Fprintf(&b, "album error: %v\n", err)
		}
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

func TestAliasWholeValue(t *testing.T) {
	r := defaultRenderer(t)
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"exact", "The Oxblood Melodians", "Jonathan Doyle"},
		{"case-insensitive", "the oxblood melodians", "Jonathan Doyle"},
		{"longer name without .*", "The Oxblood Melodians & Friends", "The Oxblood Melodians & Friends"},
		{"trailing .*", "Glenn Crytzer Orchestra", "Glenn Crytzer"},
		{"not anchored at start", "Mr. Glenn Crytzer", "Mr. Glenn Crytzer"},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, r.Alias(tt.in))
		})
	}
}

func TestBareRenderer(t *testing.T) {
	r, err := New(config.Paths{Album: []string{"album", "title"}})
	assert.NoError(t, err)

	tests := []struct {
		name    string
		album   string
		want    string
		wantErr string
	}{
		{name: "dot", album: ".", wantErr: `component 1 is "."`},
		{name: "dot dot", album: "..", wantErr: `component 1 is ".."`},
		{name: "separators removed", album: `a/b\c`, want: filepath.Join("abc", "Song.flac")},
		{name: "only separators", album: "/", wantErr: "component 1 is empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := album("X", tt.album, "", "1.1 Song")
			got, err := r.Track(a, a.Tracks[0], "", ".flac")
			if tt.wantErr != "" {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCompileErrors(t *testing.T) {
	tests := []struct {
		name string
		src  string
	}{
		{"unknown field", "albumartits"},
		{"not a string", "year"},
		{"syntax", `album +`},
		{"bad pad", `pad("x", 2)`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(config.Paths{Album: []string{"album", tt.src}})
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "paths.album[1]")
		})
	}
}
