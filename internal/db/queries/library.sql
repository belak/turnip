-- name: GetRelease :one
SELECT * FROM releases WHERE id = ?;

-- name: PutRelease :exec
INSERT INTO releases (id, data, fetched_at) VALUES (?, ?, ?)
ON CONFLICT (id) DO UPDATE SET data = excluded.data, fetched_at = excluded.fetched_at;

-- name: ListReleases :many
SELECT * FROM releases ORDER BY id;

-- name: DeleteUnusedReleases :execrows
DELETE FROM releases WHERE id NOT IN (SELECT release_id FROM albums WHERE release_id IS NOT NULL);

-- name: ListAlbums :many
SELECT * FROM albums ORDER BY path;

-- name: GetAlbum :one
SELECT * FROM albums WHERE id = ?;

-- name: GetAlbumByRelease :one
SELECT * FROM albums WHERE release_id = ?;

-- name: InsertAlbum :one
INSERT INTO albums (release_id, path, added_at) VALUES (?, ?, ?) RETURNING id;

-- name: UpdateAlbumPath :exec
UPDATE albums SET path = ? WHERE id = ?;

-- name: UpdateAlbumRelease :exec
UPDATE albums SET release_id = ? WHERE id = ?;

-- name: DeleteAlbum :exec
DELETE FROM albums WHERE id = ?;

-- name: ListTracks :many
SELECT * FROM tracks ORDER BY album_id, id;

-- name: ListAlbumTracks :many
SELECT * FROM tracks WHERE album_id = ? ORDER BY id;

-- name: InsertTrack :one
INSERT INTO tracks (album_id, file, release_track_id, audio_id, length_ms, sample_rate, bit_depth, channels)
VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING id;

-- name: UpdateTrackFile :exec
UPDATE tracks SET file = ? WHERE id = ?;

-- name: UpdateTrackReleaseTrack :exec
UPDATE tracks SET release_track_id = ? WHERE id = ?;

-- name: UpdateTrackAudio :exec
UPDATE tracks SET audio_id = ?, length_ms = ?, sample_rate = ?, bit_depth = ?, channels = ? WHERE id = ?;

-- name: ListFields :many
SELECT * FROM fields ORDER BY track_id, field;

-- name: ListAlbumFields :many
SELECT fields.* FROM fields JOIN tracks ON tracks.id = fields.track_id
WHERE tracks.album_id = ? ORDER BY fields.track_id, fields.field;

-- name: SetField :exec
INSERT INTO fields (track_id, field, value, override) VALUES (?, ?, ?, ?)
ON CONFLICT (track_id, field) DO UPDATE SET value = excluded.value, override = excluded.override;

-- name: DeleteField :exec
DELETE FROM fields WHERE track_id = ? AND field = ?;

-- name: DeleteTrackFields :exec
DELETE FROM fields WHERE track_id = ?;

-- name: ListGain :many
SELECT * FROM gain ORDER BY track_id;

-- name: ListAlbumGain :many
SELECT gain.* FROM gain JOIN tracks ON tracks.id = gain.track_id
WHERE tracks.album_id = ? ORDER BY gain.track_id;

-- name: PutGain :exec
INSERT INTO gain (track_id, audio_id, settings_key, track_gain, track_peak, album_gain, album_peak, measured_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (track_id) DO UPDATE SET
    audio_id = excluded.audio_id, settings_key = excluded.settings_key,
    track_gain = excluded.track_gain, track_peak = excluded.track_peak,
    album_gain = excluded.album_gain, album_peak = excluded.album_peak,
    measured_at = excluded.measured_at;

-- name: DeleteGain :exec
DELETE FROM gain WHERE track_id = ?;

-- name: GetImportSource :one
SELECT * FROM import_sources WHERE path = ?;

-- name: PutImportSource :exec
INSERT INTO import_sources (path, album_id, imported_at) VALUES (?, ?, ?)
ON CONFLICT (path) DO UPDATE SET album_id = excluded.album_id, imported_at = excluded.imported_at;
