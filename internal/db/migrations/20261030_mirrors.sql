-- Mirror links: each file turnip wrote in a mirror root, and the master
-- track or album it came from, plus ReplayGain measured on the mirror's
-- own files.

-- path is relative to the mirror root. A track or album leaving the
-- library sets its ID to NULL, so the next run deletes the file. key is
-- the encode key of an audio file, or the art key of a cover. tags and art
-- are the tags and embedded cover hash written to an audio file; hash and
-- size describe the whole file, mtime its stat when last verified, and
-- frames its audio (MPEG frames, or the FLAC audio identity). A row is
-- written just before its file is put in place, so after a crash a file
-- that does not match its row is rewritten.
CREATE TABLE mirror_files (
    id       INTEGER PRIMARY KEY,
    mirror   TEXT NOT NULL,
    kind     TEXT NOT NULL CHECK (kind IN ('audio', 'cover')),
    track_id INTEGER REFERENCES tracks (id) ON DELETE SET NULL,
    album_id INTEGER REFERENCES albums (id) ON DELETE SET NULL,
    path     TEXT NOT NULL,
    key      TEXT NOT NULL,
    tags     TEXT NOT NULL DEFAULT '{}',
    art      TEXT NOT NULL DEFAULT '',
    hash     TEXT NOT NULL,
    frames   TEXT NOT NULL DEFAULT '',
    size     INTEGER NOT NULL,
    mtime    INTEGER NOT NULL,
    UNIQUE (mirror, path),
    CHECK (kind = 'audio' OR track_id IS NULL),
    CHECK (kind = 'cover' OR album_id IS NULL)
) STRICT;

CREATE UNIQUE INDEX mirror_files_track ON mirror_files (mirror, track_id) WHERE track_id IS NOT NULL;
CREATE UNIQUE INDEX mirror_files_album ON mirror_files (mirror, album_id) WHERE album_id IS NOT NULL;

-- ReplayGain measured on a track's mirror file. album_key names the
-- album's mirrored tracks and their encode keys when measured, so a
-- re-encode or a change in the album's tracks measures again.
CREATE TABLE mirror_gain (
    mirror       TEXT NOT NULL,
    track_id     INTEGER NOT NULL REFERENCES tracks (id) ON DELETE CASCADE,
    settings_key TEXT NOT NULL,
    album_key    TEXT NOT NULL,
    track_gain   REAL NOT NULL,
    track_peak   REAL NOT NULL,
    album_gain   REAL NOT NULL,
    album_peak   REAL NOT NULL,
    measured_at  TEXT NOT NULL,
    PRIMARY KEY (mirror, track_id)
) STRICT;
