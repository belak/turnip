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

// TestQueries is the sqlc trial: every generated query runs against the
// ncruces driver, including RETURNING, NULL columns, partial-index upserts,
// STRICT tables, and cascading deletes.
func TestQueries(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)
	q := d.Q

	_, ok, err := Setting(ctx, q, SettingPolicyHash)
	assert.NoError(t, err)
	assert.False(t, ok)
	assert.NoError(t, q.SetSetting(ctx, dbq.SetSettingParams{Key: SettingPolicyHash, Value: "a"}))
	assert.NoError(t, q.SetSetting(ctx, dbq.SetSettingParams{Key: SettingPolicyHash, Value: "b"}))
	v, ok, err := Setting(ctx, q, SettingPolicyHash)
	assert.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "b", v)
	assert.NoError(t, q.DeleteSetting(ctx, SettingPolicyHash))

	assert.NoError(t, q.InsertRoot(ctx, dbq.InsertRootParams{ID: "r1", Kind: "master", Path: "/m"}))
	assert.Error(t, q.InsertRoot(ctx, dbq.InsertRootParams{ID: "r2", Kind: "master", Path: "/n"}))
	assert.NoError(t, q.UpdateRootPath(ctx, dbq.UpdateRootPathParams{Path: "/moved", ID: "r1"}))
	roots, err := q.ListRoots(ctx)
	assert.NoError(t, err)
	assert.Equal(t, []dbq.Root{{ID: "r1", Kind: "master", Path: "/moved"}}, roots)

	albumID, err := q.InsertAlbum(ctx, dbq.InsertAlbumParams{AddedAt: "now"})
	assert.NoError(t, err)
	trackID, err := q.InsertTrack(ctx, dbq.InsertTrackParams{
		AlbumID: albumID, Position: 1, Path: "A/B/01.flac", AudioMd5: "md5",
		AppliedTags: "{}", ObservedTags: "{}", ObservedAt: "now",
	})
	assert.NoError(t, err)
	_, err = q.InsertTrack(ctx, dbq.InsertTrackParams{
		AlbumID: albumID, Position: 2, Path: "A/B/01.flac", AppliedTags: "{}", ObservedTags: "{}",
	})
	assert.Error(t, err, "duplicate path")
	_, err = q.InsertTrack(ctx, dbq.InsertTrackParams{
		AlbumID: albumID + 99, Position: 1, Path: "x", AppliedTags: "{}", ObservedTags: "{}",
	})
	assert.Error(t, err, "foreign key")

	assert.NoError(t, q.UpdateTrackApplied(ctx, dbq.UpdateTrackAppliedParams{
		Path: "A/B/02.flac", AppliedTags: `{"TITLE":["x"]}`, ObservedTags: `{"TITLE":["x"]}`,
		ObservedSize: 10, ObservedMtime: 20, ObservedAt: "later", ID: trackID,
	}))
	assert.NoError(t, q.SetTrackMissing(ctx, dbq.SetTrackMissingParams{Missing: 1, ObservedAt: "x", ID: trackID}))
	assert.NoError(t, q.UpdateTrackObserved(ctx, dbq.UpdateTrackObservedParams{ObservedSize: 11, ID: trackID}))
	assert.NoError(t, q.UpdateTrackAudio(ctx, dbq.UpdateTrackAudioParams{AudioMd5: "md5b", ID: trackID}))
	tracks, err := q.ListAlbumTracks(ctx, albumID)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(tracks))
	assert.Equal(t, "A/B/02.flac", tracks[0].Path)
	assert.Equal(t, int64(0), tracks[0].Missing)
	assert.Equal(t, int64(11), tracks[0].ObservedSize)
	assert.Equal(t, "md5b", tracks[0].AudioMd5)

	coverID, err := q.InsertAsset(ctx, dbq.InsertAssetParams{AlbumID: albumID, Kind: "cover", Path: "A/B/cover.jpg", Hash: "h"})
	assert.NoError(t, err)
	_, err = q.InsertAsset(ctx, dbq.InsertAssetParams{AlbumID: albumID, Kind: "cover", Path: "A/B/cover.png", Hash: "h"})
	assert.Error(t, err, "second cover")
	_, err = q.InsertAsset(ctx, dbq.InsertAssetParams{AlbumID: albumID, Kind: "paired", Path: "A/B/01.lrc", Hash: "h"})
	assert.Error(t, err, "paired without track")
	_, err = q.InsertAsset(ctx, dbq.InsertAssetParams{
		AlbumID: albumID, Kind: "paired", TrackID: sql.NullInt64{Int64: trackID, Valid: true}, Path: "A/B/02.lrc", Hash: "h",
	})
	assert.NoError(t, err)
	assert.NoError(t, q.UpdateAssetApplied(ctx, dbq.UpdateAssetAppliedParams{Path: "A/C/cover.jpg", Hash: "h2", ID: coverID}))
	assert.NoError(t, q.UpdateAssetObserved(ctx, dbq.UpdateAssetObservedParams{ObservedSize: 5, ID: coverID}))
	assert.NoError(t, q.SetAssetMissing(ctx, dbq.SetAssetMissingParams{Missing: 1, ID: coverID}))
	assets, err := q.ListAssets(ctx)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(assets))
	assert.Equal(t, "A/C/cover.jpg", assets[0].Path)
	assert.Equal(t, int64(1), assets[0].Missing)
	assert.Equal(t, sql.NullInt64{Int64: trackID, Valid: true}, assets[1].TrackID)

	assert.NoError(t, q.InsertImportTags(ctx, dbq.InsertImportTagsParams{TrackID: trackID, Tags: `{"X":["y"]}`, DirDisc: 2, ReadAt: "now"}))
	imports, err := q.ListAlbumImportTags(ctx, albumID)
	assert.NoError(t, err)
	assert.Equal(t, []dbq.ImportTag{{TrackID: trackID, Tags: `{"X":["y"]}`, DirDisc: 2, ReadAt: "now"}}, imports)

	// Partial-index upserts keep one pin per album field and per track field.
	assert.NoError(t, q.SetAlbumPin(ctx, dbq.SetAlbumPinParams{AlbumID: albumID, Field: "album", Value: "a"}))
	assert.NoError(t, q.SetAlbumPin(ctx, dbq.SetAlbumPinParams{AlbumID: albumID, Field: "album", Value: "b"}))
	track := sql.NullInt64{Int64: trackID, Valid: true}
	assert.NoError(t, q.SetTrackPin(ctx, dbq.SetTrackPinParams{AlbumID: albumID, TrackID: track, Field: "title", Value: ""}))
	assert.NoError(t, q.SetTrackPin(ctx, dbq.SetTrackPinParams{AlbumID: albumID, TrackID: track, Field: "title", Value: "t"}))
	pins, err := q.ListAlbumPins(ctx, albumID)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(pins))
	assert.Equal(t, "b", pins[0].Value)
	assert.False(t, pins[0].TrackID.Valid)
	assert.Equal(t, "t", pins[1].Value)

	for _, gain := range []float64{-5.5, -6.25} {
		assert.NoError(t, q.SetAnalysis(ctx, dbq.SetAnalysisParams{
			TrackID: trackID, SettingsKey: "k", TrackGain: gain, TrackPeak: 0.5, AlbumGain: -6, AlbumPeak: 0.9, MeasuredAt: "now",
		}))
	}
	analysis, err := q.ListAlbumAnalysis(ctx, albumID)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(analysis))
	assert.Equal(t, -6.25, analysis[0].TrackGain)

	assert.NoError(t, q.SetEditionSuffix(ctx, dbq.SetEditionSuffixParams{AlbumID: albumID, Suffix: " [2014]"}))
	suffixes, err := q.ListEditionSuffixes(ctx)
	assert.NoError(t, err)
	assert.Equal(t, []dbq.EditionSuffix{{AlbumID: albumID, Suffix: " [2014]"}}, suffixes)

	assert.NoError(t, q.InsertScanFinding(ctx, dbq.InsertScanFindingParams{Kind: "missing", Path: "p", Detail: "d"}))
	assert.Error(t, q.InsertScanFinding(ctx, dbq.InsertScanFindingParams{Kind: "bogus", Path: "p"}))
	findings, err := q.ListScanFindings(ctx)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(findings))
	assert.NoError(t, q.DeleteScanFindings(ctx))

	// STRICT rejects a string in an integer column.
	_, err = d.ExecContext(ctx, "UPDATE tracks SET position = 'x' WHERE id = ?", trackID)
	assert.Error(t, err)

	// Deleting an album cascades to everything that hangs off it.
	_, err = d.ExecContext(ctx, "DELETE FROM albums WHERE id = ?", albumID)
	assert.NoError(t, err)
	for _, table := range []string{"tracks", "assets", "import_tags", "pins", "analysis", "edition_suffixes"} {
		var n int
		assert.NoError(t, d.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n))
		assert.Equal(t, 0, n, table)
	}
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
