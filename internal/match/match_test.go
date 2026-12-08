package match

import (
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/mb"
)

func ms(n int) *int { return &n }

func release(lengths ...[]int) *mb.Release {
	r := &mb.Release{ID: "r"}
	for d, disc := range lengths {
		m := mb.Medium{Position: d + 1, Format: "CD"}
		for i, l := range disc {
			id := "rt" + string(rune('a'+d)) + string(rune('1'+i))
			m.Tracks = append(m.Tracks, mb.Track{ID: id, Position: i + 1, Length: ms(l), Recording: mb.Recording{ID: "rec-" + id}})
		}
		m.TrackCount = len(m.Tracks)
		r.Media = append(r.Media, m)
	}
	return r
}

func local(number, disc string, length time.Duration, kv ...string) Local {
	tags := map[string][]string{}
	if number != "" {
		tags["TRACKNUMBER"] = []string{number}
	}
	if disc != "" {
		tags["DISCNUMBER"] = []string{disc}
	}
	for i := 0; i+1 < len(kv); i += 2 {
		tags[kv[i]] = []string{kv[i+1]}
	}
	return Local{Tags: tags, Length: length}
}

func TestMap(t *testing.T) {
	r := release([]int{100000, 200000, 300000}, []int{300000})
	locals := []Local{
		local("2", "1", 201*time.Second),
		local("9", "9", time.Second, "MUSICBRAINZ_RELEASETRACKID", "rtb1"),
		local("3", "1", 310*time.Second), // far from 300 s, but the number decides
		local("", "", 0, "MUSICBRAINZ_TRACKID", "rec-rta1"),
		local("2", "1", 200*time.Second), // its track is taken
		local("4", "1", 400*time.Second), // no such track
	}
	m := Map(r, locals)
	assert.Equal(t, []string{"rta2", "rtb1", "rta3", "rta1", "", ""}, m)

	// A release track ID the release lacks is no match.
	m = Map(r, []Local{local("", "", 0, "MUSICBRAINZ_RELEASETRACKID", "gone")})
	assert.Equal(t, []string{""}, m)
}

func TestMapUnknownLength(t *testing.T) {
	r := release([]int{100000})
	r.Media[0].Tracks[0].Length = nil
	m := Map(r, []Local{local("1", "", 100*time.Second), local("1", "", 0)})
	assert.Equal(t, []string{"rta1", ""}, m, "lengths do not matter; the second file finds its track taken")
}

func TestParseHint(t *testing.T) {
	tests := []struct {
		name string
		tags map[string][]string
		disc int
		want Hint
	}{
		{"01. Intro.flac", nil, 0, Hint{Title: "Intro", Number: 1, HasNumber: true}},
		{"07 - Some Song.flac", nil, 0, Hint{Title: "Some Song", Number: 7, HasNumber: true}},
		{"2-03 Deep Cut.flac", nil, 0, Hint{Title: "Deep Cut", Number: 3, HasNumber: true, Disc: 2}},
		{"03. Kept.flac", map[string][]string{"TITLE": {"Tagged"}}, 0, Hint{Number: 3, HasNumber: true}},
		{"03. Kept.flac", map[string][]string{"TITLE": {"Tagged"}, "TRACKNUMBER": {"3"}}, 0, Hint{}},
		{"Intro.flac", nil, 0, Hint{}},
		{"2-03 Deep Cut.flac", map[string][]string{"DISCNUMBER": {"1"}}, 0, Hint{Title: "Deep Cut", Number: 3, HasNumber: true}},
		{"00. mmhmm.flac", nil, 0, Hint{Title: "mmhmm", Number: 0, HasNumber: true}},
		{"CD2/03. Deep Cut.flac", nil, 2, Hint{Title: "Deep Cut", Number: 3, HasNumber: true, Disc: 2}},
		{"Disc 2/1-03 Deep Cut.flac", nil, 2, Hint{Title: "Deep Cut", Number: 3, HasNumber: true, Disc: 2}},
		{"CD2/x.flac", map[string][]string{"TITLE": {"T"}, "TRACKNUMBER": {"3"}}, 2, Hint{Disc: 2}},
		{"CD2/x.flac", map[string][]string{"DISCNUMBER": {"1"}}, 2, Hint{}},
	}
	for _, tt := range tests {
		tags := tt.tags
		if tags == nil {
			tags = map[string][]string{}
		}
		assert.Equal(t, tt.want, ParseHint(tt.name, tags, tt.disc), tt.name)
	}
	l := Local{Tags: map[string][]string{}, Hint: Hint{Number: 4, HasNumber: true, Disc: 2}}
	n, ok := l.Number()
	assert.Equal(t, 4, n)
	assert.True(t, ok)
	assert.Equal(t, 2, l.Disc())

	n, ok = Local{Tags: map[string][]string{"TRACKNUMBER": {"0"}}}.Number()
	assert.True(t, ok, "0 is a pregap track")
	assert.Equal(t, 0, n)
	_, ok = Local{Tags: map[string][]string{}}.Number()
	assert.False(t, ok)
}

func TestRank(t *testing.T) {
	locals := []Local{local("1", "", 100*time.Second), local("2", "", 200*time.Second)}
	prefs := Prefs{Media: []string{"CD", "Digital Media|File"}, Countries: []string{"US", "GB|UK", "Europe"}, Tolerance: 3 * time.Second}

	mk := func(id string, score int, format, country string, full *mb.Release, count int) *Candidate {
		r := &mb.Release{ID: id, Score: score, Country: country, TrackCount: count, Media: []mb.Medium{{Format: format, TrackCount: count}}}
		c := &Candidate{Release: r, Full: full}
		c.Score(locals, prefs)
		return c
	}
	fit := release([]int{101000, 199000})
	fit.Country = "XE"
	fit.ReleaseEvents = []mb.ReleaseEvent{{Area: &struct {
		Name  string   `json:"name"`
		Codes []string `json:"iso-3166-1-codes"`
	}{Name: "Europe"}}}
	off := release([]int{150000, 199000})

	cands := []*Candidate{
		mk("three-tracks", 100, "CD", "US", nil, 3),
		mk("vinyl", 100, "Vinyl", "US", nil, 2),
		mk("file-gb", 90, "File", "GB", nil, 2),
		mk("cd-durations-off", 80, "CD", "US", off, 2),
		mk("cd-fits", 50, "CD", "XE", fit, 2),
		mk("cd-us", 70, "CD", "US", nil, 2),
	}
	Rank(cands)
	var got []string
	for _, c := range cands {
		got = append(got, c.Release.ID)
	}
	assert.Equal(t, []string{"cd-fits", "cd-us", "file-gb", "vinyl", "cd-durations-off", "three-tracks"}, got)
	assert.Equal(t, 2, cands[0].Country, "Europe matches the area name")

	c := &Candidate{Release: off, Full: off}
	c.Score(locals, Prefs{Tolerance: time.Minute})
	assert.True(t, c.Checked && c.Fits, "a wider tolerance fits")
}

func TestScoreDiscLayout(t *testing.T) {
	// Two discs of two files against one medium of four tracks: the
	// lengths line up in order, but disc 2's files match no track.
	locals := []Local{
		local("1", "1", 100*time.Second), local("2", "1", 200*time.Second),
		local("1", "2", 300*time.Second), local("2", "2", 400*time.Second),
	}
	one := release([]int{100000, 200000, 300000, 400000})
	two := release([]int{100000, 200000}, []int{300000, 400000})
	prefs := Prefs{Tolerance: 3 * time.Second}

	c := &Candidate{Release: one, Full: one}
	c.Score(locals, prefs)
	assert.Equal(t, 2, c.Unmapped)
	assert.False(t, c.Checked, "durations are not compared")

	c = &Candidate{Release: two, Full: two}
	c.Score(locals, prefs)
	assert.Equal(t, 0, c.Unmapped)
	assert.True(t, c.Checked && c.Fits)

	unchecked := &Candidate{Release: &mb.Release{ID: "unchecked", TrackCount: 4}}
	unchecked.Score(locals, prefs)
	cands := []*Candidate{{Release: one, Full: one}, unchecked}
	cands[0].Score(locals, prefs)
	Rank(cands)
	assert.Equal(t, "unchecked", cands[0].Release.ID, "unmapped files rank below unchecked durations")
}

func TestPregap(t *testing.T) {
	r := release([]int{100000, 200000})
	r.Media[0].Pregap = &mb.Track{ID: "rt-pregap", Position: 0, Number: "0", Length: ms(27000), Recording: mb.Recording{ID: "rec-pregap"}}

	with := []Local{local("0", "", 27*time.Second), local("1", "", 100*time.Second), local("2", "", 200*time.Second)}
	m := Map(r, with)
	assert.Equal(t, []string{"rt-pregap", "rta1", "rta2"}, m)

	// A file without a number never takes the pregap track.
	m = Map(r, []Local{local("", "", 27*time.Second)})
	assert.Equal(t, []string{""}, m)

	for _, locals := range [][]Local{with, with[1:]} {
		c := &Candidate{Release: r, Full: r}
		c.Score(locals, Prefs{Tolerance: 3 * time.Second})
		assert.Equal(t, 0, c.CountDiff, "%d files", len(locals))
		assert.True(t, c.Checked && c.Fits, "%d files", len(locals))
	}
}
