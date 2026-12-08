package paths

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/testkit"
)

func defaultRenderer(t *testing.T) *Renderer {
	t.Helper()
	r, err := New(config.Default().Paths)
	assert.NoError(t, err)
	return r
}

// album builds a derived album. Each track is "disc.number title // artist";
// the artist defaults to the albumartist.
func album(albumartist, title, date string, tracks ...string) []meta.Values {
	var out []meta.Values
	for _, spec := range tracks {
		var disc, number int
		pos, rest, _ := strings.Cut(spec, " ")
		_, _ = fmt.Sscanf(pos, "%d.%d", &disc, &number)
		trackTitle, artist, ok := strings.Cut(rest, " // ")
		if !ok {
			artist = albumartist
		}
		v := meta.Values{}
		v.Set("album", title)
		v.Set("albumartist", albumartist)
		v.Set("date", date)
		v.Set("title", trackTitle)
		v.Set("artist", artist)
		v.Set("disc", strconv.Itoa(disc))
		// "1.00" is a pregap track, number 0; "0.0" has no number.
		if number > 0 || strings.HasSuffix(pos, ".00") {
			v.Set("number", strconv.Itoa(number))
		}
		if albumartist == meta.VariousArtists {
			v.Set("compilation", "1")
		}
		out = append(out, v)
	}
	return meta.Derive(out, 0)
}

type goldenCase struct {
	name  string
	album []meta.Values
}

func goldenCases() []goldenCase {
	comp := album("Various Artists", "Swing Sampler", "2015",
		"1.1 Shout // The Glenn Crytzer Orchestra",
		"1.2 Stomp // Jonathan Doyle Sextet",
		"1.3 Blues // Count Basie")
	compFlag := album("Bob's Label", "Label Sampler", "2010", "1.1 One // Greg Ruby Quartet")
	compFlag[0].Set("compilation", "1")

	cases := []goldenCase{
		{name: "single disc", album: album("Miles Davis", "Kind of Blue", "1959-08-17",
			"1.1 So What", "1.2 Freddie Freeloader", "1.10 Track Ten")},
		{name: "no disc numbers", album: album("Miles Davis", "Kind of Blue", "1959",
			"0.1 So What")},
		{name: "multi-disc", album: album("Glenn Crytzer", "Two Discs", "2014",
			"1.1 First", "1.2 Second", "2.1 Third")},
		{name: "compilation", album: comp},
		{name: "compilation flag without Various Artists", album: compFlag},
		{name: "Various Artists without MusicBrainz", album: album("Various Artists", "Tagged Only", "",
			"1.1 Song // Someone")},
		{name: "compilation track without an artist", album: album("Various Artists", "Sampler", "2015",
			"1.1 Song // ", "1.2 Other // Someone")},
		{name: "missing year", album: album("Artist", "Undated", "", "1.1 Song")},
		{name: "unknown artist and album", album: album("", "", "", "1.1 Song")},
		{name: "non-album bucket without numbers or year", album: album("OVERWERK", "[Non-Album Tracks]", "",
			"0.0 Into the AM Weekend Mix", "0.0 Daybreak")},
		{name: "single named after its title", album: album("OVERWERK", "Daybreak", "2016", "0.0 Daybreak")},
		{name: "pregap track", album: album("Alex Lahey", "mmhmm", "2025", "1.00 mmhmm", "1.1 The One I'm Waiting For")},
	}

	// Every replace rule.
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
		"...And Justice for All",
		"*NSYNC",
		"Harry Connick, Jr.",
		"Friend Like Me (from \u201cAladdin\u201d)",
		"Love / Hate",
		"A * B",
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
		exts := make([]string, len(c.album))
		for i := range exts {
			exts[i] = ".flac"
		}
		out := r.Album(c.album, exts)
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

	testkit.Golden(t, "render.golden", b.String())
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
		{name: "only separators", album: "/", want: filepath.Join("_", "Song.flac")},
		{name: "empty", album: "", wantErr: "component 1 is empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := album("X", tt.album, "", "1.1 Song")
			got, err := r.Track(a[0], ".flac")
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

// TestHelpers renders the fields and functions turnip adds to expr's.
func TestHelpers(t *testing.T) {
	two := album("Artist", "Album", "2001-05-01", "1.3 One", "2.10 Two // Guest")
	two[0].Set("original_date", "1958-01-20")
	one := album("Artist", "Album", "", "0.0 Loose")
	tests := []struct {
		src  string
		v    meta.Values
		want string
	}{
		{`fallback(genre, albumartist, "x")`, two[0], "Artist"},
		{`fallback(genre, "x")`, two[0], "x"},
		{`string(fallback(original_year, year))`, two[0], "1958"},
		{`string(fallback(original_year, year))`, two[1], "2001"},
		{`"a" + paren(year) + paren(genre)`, two[0], "a (2001)"},
		{`"a" + paren(year)`, one[0], "a"},
		{`wrap("", discnumber, ".") + wrap("", tracknumber, ". ") + title`, two[1], "2.10. Two"},
		{`wrap("", discnumber, ".") + wrap("", tracknumber, ". ") + title`, one[0], "Loose"},
		{`title + paren(track_artist)`, two[0], "One"},
		{`title + paren(track_artist)`, two[1], "Two (Guest)"},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			r, err := New(config.Paths{Album: []string{tt.src}})
			assert.NoError(t, err)
			got, err := r.Track(tt.v, "")
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestASCII(t *testing.T) {
	cfg := config.Default().Paths
	cfg.ASCII = true
	r, err := New(cfg)
	assert.NoError(t, err)

	a := album("Sigur Rós", "Ágætis byrjun", "1999", "1.1 Svefn-g-englar", "1.2 Straße ½ // 椎名林檎")
	got, err := r.Track(a[1], ".flac")
	assert.NoError(t, err)
	assert.Equal(t, filepath.Join("Sigur Ros", "Agaetis byrjun (1999)", "02. Strasse 1-2.flac"), got)

	// Without the option the real text stays.
	got, err = defaultRenderer(t).Track(a[1], ".flac")
	assert.NoError(t, err)
	assert.Equal(t, filepath.Join("Sigur Rós", "Ágætis byrjun (1999)", "02. Straße ½.flac"), got)

	// Symbols anyascii gives a shortcode for become capitalized words, and
	// a component the rules empty becomes "_".
	for in, want := range map[string]string{
		"\u271d":            "Cross",
		"\u271d (2007)":     "Cross (2007)",
		"I \u2764 NY":       "I Heart NY",
		"I\u2764NY":         "I Heart NY",
		"I \u2764\ufe0f NY": "I Heart NY",
		"(\u271d)":          "(Cross)",
		"\u2605":            "_",
		"?":                 "_",
	} {
		assert.Equal(t, want, r.Sanitize(in), in)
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
		{"bad fallback", `fallback(year, "x")`},
		{"bad wrap", `wrap(1, title, ")")`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(config.Paths{Album: []string{"album", tt.src}})
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "paths.album[1]")
		})
	}
}
