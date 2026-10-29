package catalog

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
)

func testRelease(t *testing.T) (*mb.Release, []byte) {
	t.Helper()
	data, err := os.ReadFile("../mb/testdata/release.json")
	assert.NoError(t, err)
	r, err := mb.Decode(data)
	assert.NoError(t, err)
	return r, data
}

func TestClassify(t *testing.T) {
	mbv := meta.Values{"title": {"Blue in Green"}, "artist": {"Miles Davis"}, "composer": {"Miles Davis, Bill Evans"}}
	want := meta.Values{"title": {"Blue in Green"}, "artist": {"Miles Davis"}, "genre": {"Jazz"}}
	assert.Equal(t, map[string]Field{
		"title":    {Values: []string{"Blue in Green"}},
		"artist":   {Values: []string{"Miles Davis"}},
		"composer": {Override: true},
		"genre":    {Values: []string{"Jazz"}, Override: true},
	}, Classify(mbv, want))
}

func TestLoad(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "turnip.db"))
	assert.NoError(t, err)
	defer d.Close()
	q := d.Q

	r, data := testRelease(t)
	ref := r.Tracks()[0]
	assert.NoError(t, q.PutRelease(ctx, dbq.PutReleaseParams{ID: r.ID, Data: string(data), FetchedAt: "then"}))
	id, err := q.InsertAlbum(ctx, dbq.InsertAlbumParams{ReleaseID: sql.NullString{String: r.ID, Valid: true}, Path: "A/B (2000)", AddedAt: "now"})
	assert.NoError(t, err)
	tid, err := q.InsertTrack(ctx, dbq.InsertTrackParams{AlbumID: id, File: "01. x.flac", ReleaseTrackID: ref.Track.ID, AudioID: "md5", LengthMs: 1500})
	assert.NoError(t, err)

	mbv, ok := meta.FromRelease(r, ref.Track.ID)
	assert.True(t, ok)
	want := mbv.Clone()
	want.Set("genre", "Jazz")
	assert.NoError(t, SaveFields(ctx, q, tid, Classify(mbv, want)))
	assert.NoError(t, q.PutGain(ctx, dbq.PutGainParams{TrackID: tid, AudioID: "old", SettingsKey: "k", MeasuredAt: "now"}))

	albums, err := Load(ctx, q)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(albums))
	a := albums[0]
	assert.False(t, a.Local())
	assert.Equal(t, r.ID, a.Release.ID)
	assert.Equal(t, "then", a.FetchedAt)
	tr := a.Tracks[0]
	assert.Equal(t, "A/B (2000)/01. x.flac", a.TrackPath(tr))
	assert.Equal(t, want, tr.Values())
	assert.Equal(t, mbv, a.MB(tr))
	assert.Equal(t, meta.Values{"genre": {"Jazz"}}, tr.Overrides())
	assert.Zero(t, tr.Gain, "gain measured on other audio is dropped")
	assert.Equal(t, "1", a.Values()[0].Get("disc_tracks"))

	one, err := LoadAlbum(ctx, q, id)
	assert.NoError(t, err)
	assert.Equal(t, a, one)

	got, fetched, err := CachedRelease(ctx, q, r.ID)
	assert.NoError(t, err)
	assert.Equal(t, r.ID, got.ID)
	assert.Equal(t, "then", fetched)
	got, _, err = CachedRelease(ctx, q, "missing")
	assert.NoError(t, err)
	assert.Zero(t, got)
}

func TestRematch(t *testing.T) {
	oldMB := meta.Values{"title": {"Old"}, "album": {"A"}, "mb_trackid": {"r1"}}
	newMB := meta.Values{"title": {"New"}, "album": {"B"}, "mb_trackid": {"r2"}}
	want := meta.Values{"title": {"Old"}, "album": {"Mine"}, "genre": {"Jazz"}, "mb_trackid": {"r1"}}
	assert.Equal(t, meta.Values{
		"title": {"New"}, "album": {"Mine"}, "genre": {"Jazz"}, "mb_trackid": {"r2"},
	}, Rematch(oldMB, newMB, want))
}
