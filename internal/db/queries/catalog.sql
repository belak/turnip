-- name: GetSetting :one
SELECT value FROM settings WHERE key = ?;

-- name: SetSetting :exec
INSERT INTO settings (key, value) VALUES (?, ?)
ON CONFLICT (key) DO UPDATE SET value = excluded.value;

-- name: DeleteSetting :exec
DELETE FROM settings WHERE key = ?;

-- name: ListRoots :many
SELECT * FROM roots ORDER BY kind;

-- name: InsertRoot :exec
INSERT INTO roots (id, kind, path) VALUES (?, ?, ?);

-- name: UpdateRootPath :exec
UPDATE roots SET path = ? WHERE id = ?;

-- name: InsertAlbum :one
INSERT INTO albums (mb_albumid, matched, added_at) VALUES (?, ?, ?)
RETURNING id;

-- name: ListAlbums :many
SELECT * FROM albums ORDER BY id;

-- name: InsertTrack :one
INSERT INTO tracks (
    album_id, position, path, audio_md5, applied_tags, applied_art,
    observed_size, observed_mtime, observed_tags, observed_art, observed_audio, observed_at,
    mb_releasetrackid, sample_rate, bit_depth, channels
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListTracks :many
SELECT * FROM tracks ORDER BY album_id, position;

-- name: ListAlbumTracks :many
SELECT * FROM tracks WHERE album_id = ? ORDER BY position;

-- name: UpdateTrackApplied :exec
UPDATE tracks SET
    path = ?, applied_tags = ?, applied_art = ?,
    observed_size = ?, observed_mtime = ?, observed_tags = ?, observed_art = ?,
    observed_audio = ?, observed_at = ?, missing = 0
WHERE id = ?;

-- name: UpdateTrackObserved :exec
UPDATE tracks SET
    observed_size = ?, observed_mtime = ?, observed_tags = ?, observed_art = ?,
    observed_audio = ?, observed_at = ?, missing = 0
WHERE id = ?;

-- name: UpdateTrackAudio :exec
UPDATE tracks SET audio_md5 = ? WHERE id = ?;

-- name: SetTrackMissing :exec
UPDATE tracks SET missing = ?, observed_at = ? WHERE id = ?;

-- name: InsertAsset :one
INSERT INTO assets (
    album_id, kind, track_id, name, path, hash, embed_hash, observed_size, observed_mtime, observed_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListAssets :many
SELECT * FROM assets ORDER BY album_id, kind, path;

-- name: ListAlbumAssets :many
SELECT * FROM assets WHERE album_id = ? ORDER BY kind, path;

-- name: UpdateAssetApplied :exec
UPDATE assets SET
    path = ?, hash = ?, embed_hash = ?, observed_size = ?, observed_mtime = ?, observed_at = ?, missing = 0
WHERE id = ?;

-- name: DeleteAsset :exec
DELETE FROM assets WHERE id = ?;

-- name: UpdateAssetObserved :exec
UPDATE assets SET observed_size = ?, observed_mtime = ?, observed_at = ?, missing = 0
WHERE id = ?;

-- name: SetAssetMissing :exec
UPDATE assets SET missing = ?, observed_at = ? WHERE id = ?;

-- name: InsertImportTags :exec
INSERT INTO import_tags (track_id, tags, dir_disc, read_at) VALUES (?, ?, ?, ?);

-- name: ListImportTags :many
SELECT import_tags.* FROM import_tags
JOIN tracks ON tracks.id = import_tags.track_id
ORDER BY tracks.album_id, tracks.position;

-- name: ListAlbumImportTags :many
SELECT import_tags.* FROM import_tags
JOIN tracks ON tracks.id = import_tags.track_id
WHERE tracks.album_id = ?
ORDER BY tracks.position;

-- name: ListPins :many
SELECT * FROM pins ORDER BY album_id, track_id, field;

-- name: ListAlbumPins :many
SELECT * FROM pins WHERE album_id = ? ORDER BY track_id, field;

-- name: SetAlbumPin :exec
INSERT INTO pins (album_id, track_id, field, value) VALUES (?, NULL, ?, ?)
ON CONFLICT (album_id, field) WHERE track_id IS NULL DO UPDATE SET value = excluded.value;

-- name: SetTrackPin :exec
INSERT INTO pins (album_id, track_id, field, value) VALUES (?, ?, ?, ?)
ON CONFLICT (track_id, field) WHERE track_id IS NOT NULL DO UPDATE SET value = excluded.value;

-- name: SetAnalysis :exec
INSERT INTO analysis (
    track_id, settings_key, track_gain, track_peak, album_gain, album_peak, measured_at
) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (track_id) DO UPDATE SET
    settings_key = excluded.settings_key,
    track_gain = excluded.track_gain,
    track_peak = excluded.track_peak,
    album_gain = excluded.album_gain,
    album_peak = excluded.album_peak,
    measured_at = excluded.measured_at;

-- name: ListAnalysis :many
SELECT analysis.* FROM analysis
JOIN tracks ON tracks.id = analysis.track_id
ORDER BY tracks.album_id, tracks.position;

-- name: ListAlbumAnalysis :many
SELECT analysis.* FROM analysis
JOIN tracks ON tracks.id = analysis.track_id
WHERE tracks.album_id = ?
ORDER BY tracks.position;

-- name: SetEditionSuffix :exec
INSERT INTO edition_suffixes (album_id, suffix) VALUES (?, ?)
ON CONFLICT (album_id) DO UPDATE SET suffix = excluded.suffix;

-- name: ListEditionSuffixes :many
SELECT * FROM edition_suffixes ORDER BY album_id;

-- name: DeleteScanFindings :exec
DELETE FROM scan_findings;

-- name: DeleteRootScanFindings :exec
DELETE FROM scan_findings WHERE root = ?;

-- name: InsertScanFinding :exec
INSERT INTO scan_findings (root, kind, path, detail) VALUES (?, ?, ?, ?);

-- name: ListScanFindings :many
SELECT * FROM scan_findings ORDER BY root, kind, path;

-- name: UpdateTrackPath :exec
UPDATE tracks SET path = ? WHERE id = ?;

-- name: UpdateAssetPath :exec
UPDATE assets SET path = ? WHERE id = ?;

-- name: DeleteAlbumPin :exec
DELETE FROM pins WHERE album_id = ? AND track_id IS NULL AND field = ?;

-- name: DeleteTrackPin :exec
DELETE FROM pins WHERE track_id = ? AND field = ?;

-- name: DeleteAlbum :exec
DELETE FROM albums WHERE id = ?;

-- name: DeleteScanFinding :exec
DELETE FROM scan_findings WHERE id = ?;

-- name: SetRelease :exec
INSERT INTO releases (album_id, mbid, data, fetched_at, accepted_at) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (album_id) DO UPDATE SET
    mbid = excluded.mbid, data = excluded.data,
    fetched_at = excluded.fetched_at, accepted_at = excluded.accepted_at;

-- name: ListReleases :many
SELECT * FROM releases ORDER BY album_id;

-- name: SetAlbumMatch :exec
UPDATE albums SET mb_albumid = ?, matched = ? WHERE id = ?;

-- name: InsertImportSource :exec
INSERT INTO import_sources (album_id, path, imported_at) VALUES (?, ?, ?);

-- name: GetImportSource :one
SELECT * FROM import_sources WHERE path = ?;

-- name: ListImportSources :many
SELECT * FROM import_sources ORDER BY album_id, path;

-- name: SetTrackReleaseTrack :exec
UPDATE tracks SET mb_releasetrackid = ? WHERE id = ?;

-- name: GetMBCache :one
SELECT * FROM mb_cache WHERE key = ?;

-- name: PutMBCache :exec
INSERT INTO mb_cache (key, body, fetched_at) VALUES (?, ?, ?)
ON CONFLICT (key) DO UPDATE SET body = excluded.body, fetched_at = excluded.fetched_at;

-- name: SetTrackFormat :exec
UPDATE tracks SET sample_rate = ?, bit_depth = ?, channels = ? WHERE id = ?;

-- name: ListOutputs :many
SELECT * FROM outputs WHERE profile = ? ORDER BY path;

-- name: InsertOutput :one
INSERT INTO outputs (
    profile, kind, track_id, album_id, path, state, encode_key, tags, art,
    hash, frame_hash, size, mtime, observed_at
) VALUES (?, ?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?, 0, ?)
RETURNING id;

-- name: UpdateOutputPending :exec
UPDATE outputs SET
    state = 'pending', path = ?, encode_key = ?, tags = ?, art = ?,
    hash = ?, frame_hash = ?, size = ?, mtime = 0, prev_hash = ?, observed_at = ?
WHERE id = ?;

-- name: UpdateOutputVerified :exec
UPDATE outputs SET path = ?, state = 'applied', mtime = ?, prev_hash = '', observed_at = ? WHERE id = ?;

-- name: TransferOutput :exec
UPDATE outputs SET track_id = ?, album_id = ? WHERE id = ?;

-- name: DeleteOutput :exec
DELETE FROM outputs WHERE id = ?;

-- name: ListOutputAnalysis :many
SELECT * FROM output_analysis WHERE profile = ? ORDER BY track_id;

-- name: SetOutputAnalysis :exec
INSERT INTO output_analysis (
    track_id, profile, settings_key, album_key, track_gain, track_peak, album_gain, album_peak, measured_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (track_id, profile) DO UPDATE SET
    settings_key = excluded.settings_key,
    album_key = excluded.album_key,
    track_gain = excluded.track_gain,
    track_peak = excluded.track_peak,
    album_gain = excluded.album_gain,
    album_peak = excluded.album_peak,
    measured_at = excluded.measured_at;
