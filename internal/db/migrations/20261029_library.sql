-- The library: albums as groups of tracks, every field value of every
-- track, the MusicBrainz release cache, measured ReplayGain, and the
-- source directories already imported.

-- data is the release JSON as fetched. An entry stays as long as an album
-- uses it; fix --refresh replaces it.
CREATE TABLE releases (
    id         TEXT PRIMARY KEY,
    data       TEXT NOT NULL,
    fetched_at TEXT NOT NULL
) STRICT;

-- path is the album directory relative to the master root. release_id is
-- NULL for a local album; at most one album uses a release, since the
-- release cache is shared.
CREATE TABLE albums (
    id         INTEGER PRIMARY KEY,
    release_id TEXT UNIQUE REFERENCES releases (id),
    path       TEXT NOT NULL UNIQUE,
    added_at   TEXT NOT NULL
) STRICT;

-- file is the track's path relative to its album directory. audio_id is
-- the audio identity: the STREAMINFO MD5, or the decoded-audio MD5 when
-- that is zero. release_track_id is '' for a track with no release track.
CREATE TABLE tracks (
    id               INTEGER PRIMARY KEY,
    album_id         INTEGER NOT NULL REFERENCES albums (id) ON DELETE CASCADE,
    file             TEXT NOT NULL,
    release_track_id TEXT NOT NULL DEFAULT '',
    audio_id         TEXT NOT NULL,
    length_ms        INTEGER NOT NULL,
    sample_rate      INTEGER NOT NULL,
    bit_depth        INTEGER NOT NULL,
    channels         INTEGER NOT NULL,
    UNIQUE (album_id, file)
) STRICT;

-- One field of one track. value is a JSON array of strings; an empty
-- array is an empty field. override is set exactly when the value differs
-- from MusicBrainz's, and for every field of a local album.
CREATE TABLE fields (
    track_id INTEGER NOT NULL REFERENCES tracks (id) ON DELETE CASCADE,
    field    TEXT NOT NULL,
    value    TEXT NOT NULL,
    override INTEGER NOT NULL CHECK (override IN (0, 1)),
    PRIMARY KEY (track_id, field)
) STRICT;

-- ReplayGain measured on a track's master file. audio_id is the audio
-- identity it was measured on; a different identity discards it.
CREATE TABLE gain (
    track_id     INTEGER PRIMARY KEY REFERENCES tracks (id) ON DELETE CASCADE,
    audio_id     TEXT NOT NULL,
    settings_key TEXT NOT NULL,
    track_gain   REAL NOT NULL,
    track_peak   REAL NOT NULL,
    album_gain   REAL NOT NULL,
    album_peak   REAL NOT NULL,
    measured_at  TEXT NOT NULL
) STRICT;

-- path is the absolute source directory of a copying import, so a re-run
-- over the same batch skips it.
CREATE TABLE import_sources (
    path        TEXT PRIMARY KEY,
    album_id    INTEGER NOT NULL REFERENCES albums (id) ON DELETE CASCADE,
    imported_at TEXT NOT NULL
) STRICT;
