# Turnip

Turnip tags, names, and tidies FLAC albums one album directory at a time.
It replaces beets for one library, but keeps no library of its own: no
database, no lock, no registry. What matters lives in or beside the files.

This README and the code's tests define its behavior. This project is
vibecoded and meant for personal use, so support is limited.

## Status

All of v2's commands are built: `tag`, `rename`, `gain`, `art`, `fix`,
`import`, and `doctor`.

```sh
turnip import ~/rips/kind-of-blue              # release prompt, review, copy in, done
turnip import --release ID --move ~/rips/x     # skip the prompt, remove the rip after
turnip fix ~/music/Artist/Album                # bring an album up to date
turnip tag ~/rips/kind-of-blue                 # release from the tags, or asked for
turnip tag --release ID ~/music/Artist/Album   # tag against another release
turnip tag --local ~/music/OVERWERK/Singles    # no release; turnip.toml holds it all
turnip tag --refresh -n DIR                    # exit 3 when MusicBrainz changed it
```

Every command takes one `DIR`: an album directory, or any file in one. Work
across many albums is a shell loop. Every write is shown first and waits
for approval on a terminal; `-n` shows the change screen and stops. Exit
status is 0 for success or nothing to do, 1 for a failure, 2 for a usage
error, and 3 when `-n` found changes. Without a terminal, a command with
changes exits 1 instead of applying; `q` at the screen exits 0 with
nothing written. Each file is written to a verified copy inside the album
directory and renamed over the original, so a crash leaves either the old
file or the new one. While a change is applied, stderr shows a line for
each step (copy, measure ReplayGain, write, move, and cleanup for
`--move`): on a terminal the step under way updates in place with the
file it is on, then ends as `[  OK  ]`, or `[FAILED]` where it stopped. `-v`
(`--verbose`) also prints every file copied or written on a line of its
own, as a log.

The change screen shows what the approval rests on: the release and
whether the durations fit it (when a track is off by more than
`musicbrainz.duration_tolerance`, 3s by default, how many are, with the
largest and total gaps), the fields that change,
every track with its rename (`(unchanged)` when others change), in
DROPPED the values nothing replaces and the other tags removed, in ART
the cover's source and target, and in STEPS what applying does, in
order, as the progress lines will name it (`write  2 files: tags, ids,
cover, replaygain`). Bookkeeping (MusicBrainz IDs, sort names, totals)
shows only as `ids` there. Another spelling of a field written under its
main tag is left out, or shown as the field's old value (`DATE: 1959
(YEAR) -> 1997`), and so is a false flag such as `COMPILATION=0`, which
means what no tag does. `v` shows every tag and every duration.

- `tag [--release ID] [--local] [--refresh] [--keep FIELDS] [--init] [-n]
  DIR`
  makes the album's text tags match its effective fields. The release is
  `--release`, else `mb_release` in `turnip.toml`, else the
  `MUSICBRAINZ_ALBUMID` every file has, else a prompt that searches
  MusicBrainz (pick `1-9`, `/` to search again, paste a release ID, `l`
  local, `s` skip). Files map to release tracks by their
  `MUSICBRAINZ_RELEASETRACKID`, else by recording, else by disc and
  track number whatever the durations; the screen flags a duration off by
  more than the tolerance.
  A medium's hidden pregap track is track 0 (`00. Title.flac`), whether or
  not the rip includes it.
  Each field is the file's own `[track]` value in `turnip.toml`, else the
  `[album]` value, else MusicBrainz's. Only `tags.fields` are written and
  every other tag is removed, except the ReplayGain tags and pictures,
  which `tag` leaves alone. Other spellings of a field, such as `ALBUM
  ARTIST`, `YEAR`, or `TOTALDISCS`, are read when the main tag is missing
  and replaced by it. A released album always gets the
  `MUSICBRAINZ_ALBUMID`, `_RELEASETRACKID`, and `_TRACKID` tags, which
  matching uses, so a released album needs no `turnip.toml` until it has
  overrides. `--keep genre,lyrics` seeds overrides from the current tags
  into a new `turnip.toml`. `--init` only writes a new `turnip.toml`, with
  a table for every track, for the release `--release`, `--local`, or the
  tags name, without the change screen or a prompt (`-n` prints it); it
  is how to start overriding an album already tagged. Saving from `e` on
  the change screen writes the file too. Once the file exists, `--release`,
  `--local`, and `--keep` are refused with what to edit instead. The
  change screen waits for `[a] apply`, `[e] edit` (the proposed
  `turnip.toml`, re-planned when saved), `[r] release`, `[q] quit`, or
  `[v] show all`. `r`, offered while the album has no `turnip.toml`
  (saved or edited), reopens the release prompt with the last search's
  results (searching first if there were none), and `s` there goes back
  to the screen. `fix` and `import` have it too.
- `rename [--root R] [-n] DIR` renames the audio files to the track
  template and moves the album directory to its template path under the
  root (`--root`, else `paths.root`), from the tags as they are. Other
  files travel with the directory. Every conflict is found before anything
  moves: two files with one name (compared case- and Unicode-folded), an
  existing album directory, a symlink along the path, another filesystem.
  Swapped names go through a temporary name and finish after a crash.
  `rename` never touches `turnip.toml`, whose tables are keyed by audio.
- `gain [-n] DIR` measures ReplayGain with `rsgain` and writes the
  `REPLAYGAIN_*` tags: track and album gain, or with `gain = "track"` in
  `turnip.toml` track gain only. Measurements are cached by the album's
  audio identities, so renames and retags never cost a re-measure. `gain`
  owns every `REPLAYGAIN_*` tag and removes the ones it does not write.
- `art [--refresh] [-n] DIR` owns the cover. `cover.jpg` or `cover.png` in
  the album directory is the intent: it is embedded in every file as a
  baseline JPEG of at most `art.embed_max` (1024) on a side, and every other
  picture is removed. With no cover file, the largest of the
  `art.cover_names` images, the files' embedded fronts, and the Cover Art
  Archive's front is written as the cover file, in its own format.
  `--refresh` redoes that choice. If the Cover Art Archive cannot be
  reached, the screen warns and the choice is made from the local images.
  With `art = "track"`, each file keeps its own front cover, normalized
  the same way.
- `fix [--release ID] [--local] [--refresh] [--root R] [-n] DIR` runs
  `tag`, `art`, `gain`, and `rename` together, with one change screen and
  one approval. It writes `turnip.toml` if tag would, measures ReplayGain
  if needed,
  writes each file once (text tags, cover, and gain tags together), and
  renames last. `--refresh` fetches the release again; only `art
  --refresh` redoes the cover. `fix` has no `--keep`: run `tag --keep`
  first. Adopting a library already under the root is a shell loop of
  `fix`.
- `import [--release ID] [--local] [--keep FIELDS] [--move | --copy]
  [--root R] [-n] SRC` plans `fix` on a rip outside the root, whose files
  it never modifies, and shows the screen. On approval it copies the rip
  into `root/.turnip-staging/` through verified copies (filtered by
  `import.include_sidecars` and `import.exclude_sidecars`; `turnip.toml`
  always travels), plans again from the copy (stopping, with nothing
  applied, if the rip changed since the review), fixes the copy, and
  moves it to its template path. The cover is art's: the rip's cover file
  is only a candidate, as with `art --refresh`, so the largest of it, the
  named images, the embedded fronts, and the Cover Art Archive's front is
  written as the target's `cover.jpg` or `cover.png`, and the rip's cover
  files and that image are not copied. With `--move`, or `import.move =
  true` unless `--copy`, it then removes what was copied, and what art
  used, from the rip. An album already at its target is finished in
  place, so an interrupted import is finished by running it again; there
  the removal follows only once fix is applied or up to date, and
  quitting or skipping leaves the rip.
- `doctor` checks the config and that `flac` and `rsgain` run.

## turnip.toml

The album's intent, in the album directory, edited by hand. Tracks are
keyed by audio identity (the FLAC STREAMINFO MD5), so retags need no
bookkeeping. On a released album the file holds only overrides: set a
field under `[album]` or a track's table to override MusicBrainz, and
delete it to follow MusicBrainz again. The change screen (`v` shows every
field) is where MusicBrainz's values are shown.

```toml
mb_release = "7e2d1c3a-..."

[album]
genre = "Jazz"

[track."60303ae22b998861bce3b28f33eec1be"]   # 03. Blue in Green.flac
composer = "Bill Evans"
```

A local album (`mb_release = ""`) holds every value, and a deleted line
clears its tag. `[]` clears any field; an empty string, `0` (except a
pregap track's number), or `false` is an error. `mb_release` is a bare
release ID; turnip takes no URLs anywhere. `gain` and `art` (`"album"` or
`"track"`) set the modes for those tools.

Turnip creates the file for a local album, for `--keep`, or for `tag
--init`; a released album without overrides has none, since its
`MUSICBRAINZ_ALBUMID` tags name the release. A new file has a table for
every track, keyed by the track's audio, with a comment naming it (`# 3.
Blue in Green`). After that it is yours, and turnip only reads it (or writes what
you save from `e` on the change screen). To change the release, set
`mb_release`; to make a released album local, delete the file and run
`tag --local`, which takes the current tags. An override that comes to
equal MusicBrainz is warned about, not removed. Files with identical audio
share a table, and a track on a local album with no table keeps its own
tags.

Releases are cached under `$XDG_CACHE_HOME/turnip/` and never expire;
`--refresh` fetches again.

## Configuration

`$XDG_CONFIG_HOME/turnip/config.toml`, or `--config` (`TURNIP_CONFIG`).
It is optional and strict: unknown keys are errors, and the file is read
over built-in defaults (`internal/config/default.toml`) that port the
beets rules. Any key it sets replaces the default; a list replaces the
whole list.

```toml
[paths]
root = "~/music"          # where rename, fix, and import put albums

[tags]
fields = ["album", "albumartist", "title", "artist", "date"]  # the keep list
featured_artists = "title"  # "Song (feat. B)" by "A"; default "artist": "A feat. B"

[import]
move = true               # remove what import copied from the rip; --copy keeps it
exclude_sidecars = ["*.m3u", "*.m3u8", "*.cue"]  # non-audio files import leaves

[musicbrainz]
duration_tolerance = "10s"  # flag and rank lower beyond this; default "3s"

[helpers]
flac = "flac"             # a name on PATH, or a path
rsgain = "rsgain"
```

`paths.ascii = true` transliterates every path component to ASCII. Every
flag also reads `TURNIP_<FLAG>` from the environment.

## Development

The Nix dev shell (loaded by direnv) provides Go and the helpers Turnip
runs: `flac` and `rsgain`.

```sh
just build   # tmp/turnip
just test
just lint
just fmt
```

Test fixtures are generated during tests with `flac`; nothing is copied
from a real library.
