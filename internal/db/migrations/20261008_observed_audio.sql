-- The audio identity of a track's file as last observed, so a replaced
-- file stays flagged after its new stat is cached. Empty until observed.
ALTER TABLE tracks ADD COLUMN observed_audio TEXT NOT NULL DEFAULT '';
