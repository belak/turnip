-- MusicBrainz state: each matched album's accepted release snapshot, the
-- source each copying import came from, the release track each catalogued
-- track maps to, and the disposable lookup cache.

-- data is the release JSON as fetched; it stays authoritative for the
-- album until an approved import or refresh replaces it.
CREATE TABLE releases (
    album_id    INTEGER PRIMARY KEY REFERENCES albums (id) ON DELETE CASCADE,
    mbid        TEXT NOT NULL,
    data        TEXT NOT NULL,
    fetched_at  TEXT NOT NULL,
    accepted_at TEXT NOT NULL
) STRICT;

-- path is the absolute source album directory of a copying import.
CREATE TABLE import_sources (
    id          INTEGER PRIMARY KEY,
    album_id    INTEGER NOT NULL REFERENCES albums (id) ON DELETE CASCADE,
    path        TEXT NOT NULL UNIQUE,
    imported_at TEXT NOT NULL
) STRICT;

-- The release track a track maps to; empty for an unmatched local track.
ALTER TABLE tracks ADD COLUMN mb_releasetrackid TEXT NOT NULL DEFAULT '';

-- Raw MusicBrainz responses by request. Disposable.
CREATE TABLE mb_cache (
    key        TEXT PRIMARY KEY,
    body       TEXT NOT NULL,
    fetched_at TEXT NOT NULL
) STRICT;
