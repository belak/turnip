package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/db/dbq"
)

func openTest(t *testing.T) *DB {
	t.Helper()
	d, err := Open(context.Background(), filepath.Join(t.TempDir(), "with space", "turnip.db"))
	assert.NoError(t, err)
	t.Cleanup(func() { d.Close() })
	return d
}

func TestOpenExisting(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "turnip.db")
	_, err := OpenExisting(ctx, path)
	assert.IsError(t, err, ErrNotFound)

	d, err := Open(ctx, path)
	assert.NoError(t, err)
	assert.NoError(t, d.Close())

	d, err = OpenExisting(ctx, path)
	assert.NoError(t, err)
	pending, err := Pending(ctx, d.DB)
	assert.NoError(t, err)
	assert.Equal(t, 0, len(pending))
	assert.NoError(t, d.Close())
}

// TestOneAlbumPerRelease checks that a release has at most one album,
// while any number of local albums have none.
func TestOneAlbumPerRelease(t *testing.T) {
	ctx := context.Background()
	q := openTest(t).Q
	r1 := sql.NullString{String: "r1", Valid: true}
	assert.NoError(t, q.PutRelease(ctx, dbq.PutReleaseParams{ID: "r1", Data: "{}", FetchedAt: "now"}))
	id, err := q.InsertAlbum(ctx, dbq.InsertAlbumParams{ReleaseID: r1, Path: "A", AddedAt: "now"})
	assert.NoError(t, err)
	_, err = q.InsertAlbum(ctx, dbq.InsertAlbumParams{ReleaseID: r1, Path: "B", AddedAt: "now"})
	assert.Error(t, err)
	al, err := q.GetAlbumByRelease(ctx, r1)
	assert.NoError(t, err)
	assert.Equal(t, id, al.ID)

	_, err = q.InsertAlbum(ctx, dbq.InsertAlbumParams{Path: "C", AddedAt: "now"})
	assert.NoError(t, err)
	_, err = q.InsertAlbum(ctx, dbq.InsertAlbumParams{Path: "D", AddedAt: "now"})
	assert.NoError(t, err)
}

// TestQueries runs the generated queries against the ncruces driver,
// including RETURNING, NULL columns, upserts, and cascading deletes.
func TestQueries(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)
	q := d.Q

	assert.NoError(t, q.PutRelease(ctx, dbq.PutReleaseParams{ID: "r1", Data: "{}", FetchedAt: "then"}))
	assert.NoError(t, q.PutRelease(ctx, dbq.PutReleaseParams{ID: "r1", Data: `{"id":"r1"}`, FetchedAt: "now"}))
	assert.NoError(t, q.PutRelease(ctx, dbq.PutReleaseParams{ID: "r2", Data: "{}", FetchedAt: "now"}))
	rel, err := q.GetRelease(ctx, "r1")
	assert.NoError(t, err)
	assert.Equal(t, `{"id":"r1"}`, rel.Data)

	matched, err := q.InsertAlbum(ctx, dbq.InsertAlbumParams{ReleaseID: sql.NullString{String: "r1", Valid: true}, Path: "A/B", AddedAt: "now"})
	assert.NoError(t, err)
	local, err := q.InsertAlbum(ctx, dbq.InsertAlbumParams{Path: "C/D", AddedAt: "now"})
	assert.NoError(t, err)
	_, err = q.InsertAlbum(ctx, dbq.InsertAlbumParams{Path: "A/B", AddedAt: "now"})
	assert.Error(t, err, "album paths are unique")
	_, err = q.InsertAlbum(ctx, dbq.InsertAlbumParams{ReleaseID: sql.NullString{String: "nope", Valid: true}, Path: "E", AddedAt: "now"})
	assert.Error(t, err, "release must be cached")

	n, err := q.DeleteUnusedReleases(ctx)
	assert.NoError(t, err)
	assert.Equal(t, int64(1), n)
	rels, err := q.ListReleases(ctx)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(rels))

	track, err := q.InsertTrack(ctx, dbq.InsertTrackParams{AlbumID: matched, File: "01.flac", AudioID: "md5", LengthMs: 1000, SampleRate: 44100, BitDepth: 16, Channels: 2})
	assert.NoError(t, err)
	_, err = q.InsertTrack(ctx, dbq.InsertTrackParams{AlbumID: matched, File: "01.flac", AudioID: "md5"})
	assert.Error(t, err, "files are unique within an album")
	assert.NoError(t, q.UpdateTrackFile(ctx, dbq.UpdateTrackFileParams{File: "01. So What.flac", ID: track}))

	assert.NoError(t, q.SetField(ctx, dbq.SetFieldParams{TrackID: track, Field: "title", Value: `["So What"]`}))
	assert.NoError(t, q.SetField(ctx, dbq.SetFieldParams{TrackID: track, Field: "title", Value: `["So what"]`, Override: 1}))
	assert.NoError(t, q.SetField(ctx, dbq.SetFieldParams{TrackID: track, Field: "genre", Value: `["Jazz"]`, Override: 1}))
	fields, err := q.ListAlbumFields(ctx, matched)
	assert.NoError(t, err)
	assert.Equal(t, []dbq.Field{
		{TrackID: track, Field: "genre", Value: `["Jazz"]`, Override: 1},
		{TrackID: track, Field: "title", Value: `["So what"]`, Override: 1},
	}, fields)
	_, err = d.ExecContext(ctx, `INSERT INTO fields (track_id, field, value, override) VALUES (?, 'x', '[]', 2)`, track)
	assert.Error(t, err)

	assert.NoError(t, q.PutGain(ctx, dbq.PutGainParams{TrackID: track, AudioID: "md5", SettingsKey: "k", TrackGain: -1, MeasuredAt: "now"}))
	assert.NoError(t, q.PutImportSource(ctx, dbq.PutImportSourceParams{Path: "/rips/a", AlbumID: matched, ImportedAt: "now"}))
	src, err := q.GetImportSource(ctx, "/rips/a")
	assert.NoError(t, err)
	assert.Equal(t, matched, src.AlbumID)

	// Deleting an album takes its tracks, fields, gain, and sources.
	assert.NoError(t, q.DeleteAlbum(ctx, matched))
	tracks, _ := q.ListTracks(ctx)
	all, _ := q.ListFields(ctx)
	gains, _ := q.ListGain(ctx)
	_, err = q.GetImportSource(ctx, "/rips/a")
	assert.IsError(t, err, sql.ErrNoRows)
	assert.Equal(t, 0, len(tracks)+len(all)+len(gains))

	albums, err := q.ListAlbums(ctx)
	assert.NoError(t, err)
	assert.Equal(t, []dbq.Album{{ID: local, Path: "C/D", AddedAt: "now"}}, albums)
}

func TestTxRollback(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)
	err := d.Tx(ctx, func(q *dbq.Queries) error {
		_, err := q.InsertAlbum(ctx, dbq.InsertAlbumParams{AddedAt: "now"})
		assert.NoError(t, err)
		return sql.ErrTxDone
	})
	assert.IsError(t, err, sql.ErrTxDone)
	albums, err := d.Q.ListAlbums(ctx)
	assert.NoError(t, err)
	assert.Equal(t, 0, len(albums))
}
