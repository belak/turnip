-- name: ListMirrorFiles :many
SELECT * FROM mirror_files WHERE mirror = ? ORDER BY path;

-- name: PutMirrorFile :one
INSERT INTO mirror_files (mirror, kind, track_id, album_id, path, key, tags, art, hash, frames, size, mtime)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id;

-- name: UpdateMirrorFile :exec
UPDATE mirror_files SET path = ?, key = ?, tags = ?, art = ?, hash = ?, frames = ?, size = ?, mtime = ?
WHERE id = ?;

-- name: UpdateMirrorFilePath :exec
UPDATE mirror_files SET path = ?, mtime = ? WHERE id = ?;

-- name: DeleteMirrorFile :exec
DELETE FROM mirror_files WHERE id = ?;

-- name: ListMirrorGain :many
SELECT * FROM mirror_gain WHERE mirror = ? ORDER BY track_id;

-- name: PutMirrorGain :exec
INSERT INTO mirror_gain (mirror, track_id, settings_key, album_key, track_gain, track_peak, album_gain, album_peak, measured_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (mirror, track_id) DO UPDATE SET
    settings_key = excluded.settings_key, album_key = excluded.album_key,
    track_gain = excluded.track_gain, track_peak = excluded.track_peak,
    album_gain = excluded.album_gain, album_peak = excluded.album_peak,
    measured_at = excluded.measured_at;
