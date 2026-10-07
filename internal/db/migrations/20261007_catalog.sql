-- The catalog: identity, import snapshots, pins, analysis, and the last
-- applied and observed state of every master file.

CREATE TABLE settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;

CREATE TABLE roots (
    id   TEXT PRIMARY KEY,
    kind TEXT NOT NULL UNIQUE,
    path TEXT NOT NULL
) STRICT;

CREATE TABLE albums (
    id         INTEGER PRIMARY KEY,
    kind       TEXT NOT NULL DEFAULT 'album' CHECK (kind = 'album'),
    mb_albumid TEXT NOT NULL DEFAULT '',
    matched    INTEGER NOT NULL DEFAULT 0 CHECK (matched IN (0, 1)),
    added_at   TEXT NOT NULL
) STRICT;

-- path is the last applied root-relative path. audio_md5 is the audio
-- identity: the STREAMINFO MD5, or the decoded-audio MD5 when that is zero.
-- Tags are JSON objects of tag name to values.
CREATE TABLE tracks (
    id             INTEGER PRIMARY KEY,
    album_id       INTEGER NOT NULL REFERENCES albums (id) ON DELETE CASCADE,
    position       INTEGER NOT NULL,
    path           TEXT NOT NULL UNIQUE,
    audio_md5      TEXT NOT NULL,
    applied_tags   TEXT NOT NULL,
    applied_art    TEXT NOT NULL,
    observed_size  INTEGER NOT NULL,
    observed_mtime INTEGER NOT NULL,
    observed_tags  TEXT NOT NULL,
    observed_art   TEXT NOT NULL,
    observed_at    TEXT NOT NULL,
    missing        INTEGER NOT NULL DEFAULT 0 CHECK (missing IN (0, 1)),
    UNIQUE (album_id, position)
) STRICT;

-- Album files other than audio: the cover and sidecars. name is a
-- sidecar's path relative to its album directory, kept when the album
-- moves; a paired sidecar (.lrc) follows its track instead. hash is the
-- SHA-256 of the last applied content, and embed_hash, for the cover, that
-- of the embedded copy derived from it.
CREATE TABLE assets (
    id             INTEGER PRIMARY KEY,
    album_id       INTEGER NOT NULL REFERENCES albums (id) ON DELETE CASCADE,
    kind           TEXT NOT NULL CHECK (kind IN ('cover', 'sidecar', 'paired')),
    track_id       INTEGER REFERENCES tracks (id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    path           TEXT NOT NULL UNIQUE,
    hash           TEXT NOT NULL,
    embed_hash     TEXT NOT NULL DEFAULT '',
    observed_size  INTEGER NOT NULL,
    observed_mtime INTEGER NOT NULL,
    observed_at    TEXT NOT NULL,
    missing        INTEGER NOT NULL DEFAULT 0 CHECK (missing IN (0, 1)),
    CHECK ((kind = 'paired') = (track_id IS NOT NULL))
) STRICT;

CREATE UNIQUE INDEX assets_one_cover ON assets (album_id) WHERE kind = 'cover';

-- Every tag read from each file at import, before anything was stripped.
-- dir_disc is the disc number from a CD1/Disc 2 directory, or 0.
CREATE TABLE import_tags (
    track_id INTEGER PRIMARY KEY REFERENCES tracks (id) ON DELETE CASCADE,
    tags     TEXT NOT NULL,
    dir_disc INTEGER NOT NULL DEFAULT 0,
    read_at  TEXT NOT NULL
) STRICT;

-- An empty value pins the field empty.
CREATE TABLE pins (
    id       INTEGER PRIMARY KEY,
    album_id INTEGER NOT NULL REFERENCES albums (id) ON DELETE CASCADE,
    track_id INTEGER REFERENCES tracks (id) ON DELETE CASCADE,
    field    TEXT NOT NULL,
    value    TEXT NOT NULL
) STRICT;

CREATE UNIQUE INDEX pins_album_field ON pins (album_id, field) WHERE track_id IS NULL;
CREATE UNIQUE INDEX pins_track_field ON pins (track_id, field) WHERE track_id IS NOT NULL;

CREATE TABLE analysis (
    track_id     INTEGER PRIMARY KEY REFERENCES tracks (id) ON DELETE CASCADE,
    settings_key TEXT NOT NULL,
    track_gain   REAL NOT NULL,
    track_peak   REAL NOT NULL,
    album_gain   REAL NOT NULL,
    album_peak   REAL NOT NULL,
    measured_at  TEXT NOT NULL
) STRICT;

CREATE TABLE edition_suffixes (
    album_id INTEGER PRIMARY KEY REFERENCES albums (id) ON DELETE CASCADE,
    suffix   TEXT NOT NULL
) STRICT;

-- Results of the last doctor --scan. Disposable.
CREATE TABLE scan_findings (
    id     INTEGER PRIMARY KEY,
    kind   TEXT NOT NULL CHECK (kind IN ('uncatalogued', 'missing', 'changed')),
    path   TEXT NOT NULL,
    detail TEXT NOT NULL
) STRICT;
