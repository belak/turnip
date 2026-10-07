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
	r := release([]int{100000, 200000}, []int{300000})
	locals := []Local{
		local("2", "1", 201*time.Second),
		local("9", "9", time.Second, "MUSICBRAINZ_RELEASETRACKID", "rtb1"),
		local("1", "1", 110*time.Second), // too far from 100 s
		local("", "", 0, "MUSICBRAINZ_TRACKID", "rec-rta1"),
		local("2", "1", 200*time.Second), // its track is taken
	}
	m := Map(r, locals)
	assert.Equal(t, []string{"rta2", "rtb1", "", "rta1", ""}, m.Tracks)
	assert.Equal(t, []string{ByPosition, ByReleaseTrack, "", ByRecording, ""}, m.By)
	assert.Equal(t, []int{2, 4}, m.Unmapped())
	assert.Equal(t, 0, len(m.Free(r)))

	// A release track ID the release lacks is no match.
	m = Map(r, []Local{local("", "", 0, "MUSICBRAINZ_RELEASETRACKID", "gone")})
	assert.Equal(t, []string{""}, m.Tracks)
	assert.Equal(t, 3, len(m.Free(r)))
}

func TestMapUnknownLength(t *testing.T) {
	r := release([]int{100000})
	r.Media[0].Tracks[0].Length = nil
	m := Map(r, []Local{local("1", "", 100*time.Second)})
	assert.Equal(t, []string{""}, m.Tracks)
}

func TestParseHint(t *testing.T) {
	tests := []struct {
		name string
		tags map[string][]string
		want Hint
	}{
		{"01. Intro.flac", nil, Hint{Title: "Intro", Number: 1}},
		{"07 - Some Song.flac", nil, Hint{Title: "Some Song", Number: 7}},
		{"2-03 Deep Cut.flac", nil, Hint{Title: "Deep Cut", Number: 3, Disc: 2}},
		{"03. Kept.flac", map[string][]string{"TITLE": {"Tagged"}}, Hint{Number: 3}},
		{"03. Kept.flac", map[string][]string{"TITLE": {"Tagged"}, "TRACKNUMBER": {"3"}}, Hint{}},
		{"Intro.flac", nil, Hint{}},
		{"2-03 Deep Cut.flac", map[string][]string{"DISCNUMBER": {"1"}}, Hint{Title: "Deep Cut", Number: 3}},
	}
	for _, tt := range tests {
		tags := tt.tags
		if tags == nil {
			tags = map[string][]string{}
		}
		assert.Equal(t, tt.want, ParseHint(tt.name, tags, 0), tt.name)
	}
	l := Local{Tags: map[string][]string{}, Hint: Hint{Number: 4, Disc: 2}}
	assert.Equal(t, 4, l.Number())
	assert.Equal(t, 2, l.Disc())
}

func TestRank(t *testing.T) {
	locals := []Local{local("1", "", 100*time.Second), local("2", "", 200*time.Second)}
	prefs := Prefs{Media: []string{"CD", "Digital Media|File"}, Countries: []string{"US", "GB|UK", "Europe"}}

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
}
