-- Export state: each profile's owned outputs and the ReplayGain measured on
-- them, each master track's audio format for the export format gate, and
-- the root each scan finding belongs to.

-- One owned file in a profile root: an encoded track (audio) or an album's
-- cover.jpg (cover). Forgetting the track or album sets its ID to NULL; the
-- row survives so export can prune the file, or move it to a live item that
-- claims its path. state is pending from just before a write is published
-- until it is verified there. encode_key is the JSON encode key of an audio
-- output, or the art key of a cover. tags and art are the tags and embedded
-- cover hash written to an audio output. hash and size describe the whole
-- file as written, frame_hash its MPEG audio frames; mtime is its stat as
-- last verified, 0 while pending. prev_hash is, while pending, the hash of
-- the owned content the write replaces, or '' for a new output.
CREATE TABLE outputs (
    id          INTEGER PRIMARY KEY,
    profile     TEXT NOT NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('audio', 'cover')),
    track_id    INTEGER REFERENCES tracks (id) ON DELETE SET NULL,
    album_id    INTEGER REFERENCES albums (id) ON DELETE SET NULL,
    path        TEXT NOT NULL,
    state       TEXT NOT NULL CHECK (state IN ('pending', 'applied')),
    encode_key  TEXT NOT NULL,
    tags        TEXT NOT NULL DEFAULT '{}',
    art         TEXT NOT NULL DEFAULT '',
    hash        TEXT NOT NULL,
    frame_hash  TEXT NOT NULL DEFAULT '',
    size        INTEGER NOT NULL,
    mtime       INTEGER NOT NULL DEFAULT 0,
    prev_hash   TEXT NOT NULL DEFAULT '',
    observed_at TEXT NOT NULL,
    UNIQUE (profile, path),
    CHECK (kind = 'audio' OR track_id IS NULL),
    CHECK (kind = 'cover' OR album_id IS NULL)
) STRICT;

CREATE UNIQUE INDEX outputs_track ON outputs (profile, track_id) WHERE track_id IS NOT NULL;
CREATE UNIQUE INDEX outputs_cover ON outputs (profile, album_id) WHERE album_id IS NOT NULL;

-- ReplayGain measured on a track's output in a profile. album_key names the
-- album's tracks and their encode keys when it was measured, so a changed
-- membership or a re-encode measures again.
CREATE TABLE output_analysis (
    track_id     INTEGER NOT NULL REFERENCES tracks (id) ON DELETE CASCADE,
    profile      TEXT NOT NULL,
    settings_key TEXT NOT NULL,
    album_key    TEXT NOT NULL,
    track_gain   REAL NOT NULL,
    track_peak   REAL NOT NULL,
    album_gain   REAL NOT NULL,
    album_peak   REAL NOT NULL,
    measured_at  TEXT NOT NULL,
    PRIMARY KEY (track_id, profile)
) STRICT;

-- The master file's audio format as last read; 0 until read.
ALTER TABLE tracks ADD COLUMN sample_rate INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tracks ADD COLUMN bit_depth INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tracks ADD COLUMN channels INTEGER NOT NULL DEFAULT 0;

-- The root kind a finding's path is relative to: master or profile:NAME.
ALTER TABLE scan_findings ADD COLUMN root TEXT NOT NULL DEFAULT 'master';
