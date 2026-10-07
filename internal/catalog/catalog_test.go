package catalog

import (
	"database/sql"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rsgain"
)

func track(id int64, path string, kv ...string) *Track {
	tags := map[string][]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		tags[kv[i]] = append(tags[kv[i]], kv[i+1])
	}
	return &Track{Row: dbq.Track{ID: id, Path: path}, Import: meta.TrackTags{Tags: tags}}
}

func TestDir(t *testing.T) {
	tests := []struct {
		paths []string
		want  string
	}{
		{[]string{"A/B/01.flac", "A/B/02.flac"}, "A/B"},
		{[]string{"A/B/CD1/01.flac", "A/B/CD2/01.flac"}, "A/B"},
		{[]string{"A/B/01.flac", "A/B/CD2/01.flac"}, "A/B"},
		{[]string{"A/01.flac"}, "A"},
	}
	for _, tt := range tests {
		a := &Album{}
		for i, p := range tt.paths {
			a.Tracks = append(a.Tracks, track(int64(i), p))
		}
		assert.Equal(t, tt.want, a.Dir())
	}
}

func TestDesired(t *testing.T) {
	r, err := paths.New(config.Default().Paths)
	assert.NoError(t, err)
	pol := Policy{Renderer: r, ReplayGain: true}

	a := &Album{
		Tracks: []*Track{
			track(1, "x/1.flac", "ALBUM", "Blue", "ALBUMARTIST", "Miles", "TITLE", "So What", "TRACKNUMBER", "1",
				"DATE", "1959", "ALBUM ARTIST", "dup", "UNSYNCEDLYRICS", "la"),
			track(2, "x/2.flac", "ALBUM", "Blue", "ALBUMARTIST", "Miles", "TITLE", "Freddie", "TRACKNUMBER", "2", "DATE", "1959"),
		},
		Pins: []dbq.Pin{
			{Field: "albumartist", Value: "Miles Davis"},
			{TrackID: sql.NullInt64{Int64: 2, Valid: true}, Field: "title", Value: "Freddie Freeloader"},
			{Field: "year", Value: "2000"},
		},
	}
	a.Tracks[0].Analysis = &dbq.Analysis{SettingsKey: rsgain.SettingsKey, TrackGain: -5.07, TrackPeak: 0.24411, AlbumGain: -5.3, AlbumPeak: 0.5}

	d := pol.Desired(a)
	assert.Equal(t, 1, len(d.PinErrs), "derived fields cannot be pinned")
	assert.True(t, d.NeedsAnalysis, "track 2 has no analysis")
	assert.Equal(t, "Miles Davis/Blue (1959)", d.Paths.Dir)
	assert.Equal(t, "Miles Davis/Blue (1959)/02. Freddie Freeloader.flac", d.Paths.Tracks[1])
	assert.Equal(t, map[string][]string{
		"ALBUM": {"Blue"}, "ALBUMARTIST": {"Miles Davis"}, "DATE": {"1959"}, "TITLE": {"So What"},
		"TRACKNUMBER": {"1"}, "TRACKTOTAL": {"2"}, "LYRICS": {"la"},
		"REPLAYGAIN_TRACK_GAIN": {"-5.07 dB"}, "REPLAYGAIN_TRACK_PEAK": {"0.244110"},
		"REPLAYGAIN_ALBUM_GAIN": {"-5.30 dB"}, "REPLAYGAIN_ALBUM_PEAK": {"0.500000"},
	}, d.Tags[0])
	_, hasGain := d.Tags[1]["REPLAYGAIN_TRACK_GAIN"]
	assert.False(t, hasGain)
}

func TestAssetPath(t *testing.T) {
	a := &Album{Tracks: []*Track{track(7, "Old/01. A.flac")}}
	paired := dbq.Asset{Kind: Paired, Name: "01. A.LRC", Path: "Old/01. A.LRC", TrackID: sql.NullInt64{Int64: 7, Valid: true}}
	assert.Equal(t, "New/01. B.lrc", a.AssetPath(paired, "New", []string{"New/01. B.flac"}))
	side := dbq.Asset{Kind: Sidecar, Name: "CD1/rip.log", Path: "Old/CD1/rip.log"}
	assert.Equal(t, "New/CD1/rip.log", a.AssetPath(side, "New", []string{"New/01. B.flac"}))
	assert.Equal(t, "New/cover.png", CoverPath("New", "png"))
}

func TestTagDiff(t *testing.T) {
	a := map[string][]string{"A": {"1"}, "B": {"x", "y"}, "C": {"same"}}
	b := map[string][]string{"B": {"x"}, "C": {"same"}, "D": {"new"}}
	assert.Equal(t, []string{"A", "B", "D"}, TagDiff(a, b))
	assert.True(t, SameTags(a, a))
	assert.False(t, SameTags(a, b))
}

func TestPolicyHash(t *testing.T) {
	base := config.Default()
	h := PolicyHash(base)
	same := config.Default()
	same.Library.Master = "/elsewhere"
	same.Profiles = map[string]config.Profile{"mp3": {Root: "/mp3", EncoderArgs: []string{"-V2"}}}
	same.MB.CacheHours, same.MB.RefreshCacheHours = 1, 1
	same.Match.Media = []string{"Vinyl"}
	assert.Equal(t, h, PolicyHash(same), "roots, profiles, matching, and caching do not count")
	changed := config.Default()
	changed.Art.EmbedMax = 600
	assert.NotEqual(t, h, PolicyHash(changed))
	featured := config.Default()
	featured.Policy.FeaturedArtists = false
	assert.NotEqual(t, h, PolicyHash(featured))
}
