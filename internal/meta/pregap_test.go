package meta_test

import (
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
)

func TestPregapNumber(t *testing.T) {
	r := &mb.Release{ID: "r", Title: "mmhmm", Media: []mb.Medium{{
		Position: 1,
		Pregap:   &mb.Track{ID: "rt-0", Position: 0, Number: "0", Title: "mmhmm"},
		Tracks:   []mb.Track{{ID: "rt-1", Position: 1, Number: "1", Title: "One"}, {ID: "rt-2", Position: 2, Number: "2", Title: "Two"}},
	}}}
	v, ok := meta.FromRelease(r, "rt-0", false)
	assert.True(t, ok)
	assert.Equal(t, []string{"0"}, v["number"])

	assert.Equal(t, []string{"0"}, meta.FromTags(map[string][]string{"TRACKNUMBER": {"00"}})["number"])
	assert.False(t, meta.FromTags(map[string][]string{"DISCNUMBER": {"0"}}).Has("disc"), "only the track number takes 0")
	assert.False(t, meta.FromTags(map[string][]string{"TRACKNUMBER": {"x"}}).Has("number"))

	one, _ := meta.FromRelease(r, "rt-1", false)
	two, _ := meta.FromRelease(r, "rt-2", false)
	got := meta.Derive([]meta.Values{v, one, two}, 1)
	for _, d := range got {
		assert.Equal(t, "2", d.Get("disc_tracks"), "MusicBrainz does not count the pregap track")
	}
}
