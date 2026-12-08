# Turnip

[![0rwx: x, AI made](https://img.shields.io/badge/0rwx-x%3A%20AI%20made-orange)](https://0rwx.com)

Turnip tags, names, and tidies FLAC albums against MusicBrainz, one album
directory at a time, with MP3s beside them for what was only ever
released lossy. It does the job beets does for a lossless library,
without a library database: everything Turnip knows about an album lives in
the album's own files, plus a small `turnip.toml` beside them when you want
to override something.

**Turnip is an experimental, fully vibecoded project.** On the
[0rwx](https://0rwx.com) scale it is `x`, "AI made": AI agents wrote the
code, and it is curated by what it does rather than read line by line. It
is built for one person's library. Commands, config, and file formats
change without migrations, and support is limited.

## Why not beets?

Beets does far more than Turnip, and it is a good tool. Turnip gives up
that breadth for a few things that matter when the library is the copy you
care about:

- **No database to drift.** Beets keeps a library database that has to
  agree with the files, so an album moved or retagged by another tool
  leaves the two disagreeing. Turnip reads the album every time it runs.
  There is nothing to import into, resync, or back up separately, and any
  other tool can touch the files.
- **Every write is shown first.** Each command plans, then shows a change
  screen: the release it matched and whether the track durations fit it,
  each tag that changes, every rename, any value that would be dropped
  with nothing replacing it, the cover, and the steps applying will take.
  Nothing is written until you approve.
- **Hard to lose files.** Each file is written to a verified copy and
  renamed over the original, so a crash leaves the old file or the new
  one, never a mix. `import` copies the rip and never modifies it. The
  tests kill Turnip partway through writes to check this.
- **Overrides are text.** When MusicBrainz is wrong, or you just want
  something else, the fix goes in `turnip.toml` beside the album. It is
  keyed by each track's audio, so it survives renames and retags, and
  deleting a line follows MusicBrainz again.
- **One binary.** Turnip is a single Go binary. Its tools work on one
  album; `fix` brings the whole library up to date with them, and `mirror`
  keeps an MP3 copy of it for a player.

What it does not do: formats other than FLAC and MP3 in the library,
metadata sources other than MusicBrainz, queries, playlists, or plugins.
If you need those, beets is the better fit.

## Getting started

Build with `just build` (to `tmp/turnip`) or `nix build`. Turnip runs
`flac`, `rsgain`, and `lame`, so they need to be on `PATH`; `turnip doctor`
checks them and the config. Then tell Turnip where the library is:

```toml
# ~/.config/turnip/config.toml
[paths]
root = "~/music"
```

```sh
turnip init --library                          # mark ~/music as the library, once
turnip import ~/rips/kind-of-blue              # pick the release, review, copy in
turnip import --release ID --move ~/rips/x     # skip the prompt, remove the rip after
turnip fix                                     # bring every album up to date
turnip fix ~/music/Artist                      # just the albums under a folder
turnip tag ~/music/Artist/Album                # adopt an album turnip did not import
turnip tag --local ~/music/OVERWERK/Singles    # no release; turnip.toml holds it all

turnip init --mirror default                   # mark a new mirror's root, once
turnip mirror                                  # sync the MP3 copy for a player
```

`init --library` writes a hidden `.turnip-library` in the root, and
`init --mirror NAME` a `.turnip-mirror` in the mirror's. Commands that
use a root refuse one without its marker: an unmounted share leaves an
empty directory, which would otherwise look like a new library or
mirror.

The tools (`tag`, `art`, `gain`, `compress`, `rename`) take one album
directory, or any file in one; `fix` and `mirror` work on the whole
library. On a terminal each shows the change screen and waits: `a`
applies, `e` edits the proposed `turnip.toml` and plans again, `r` picks
another release, `v` shows every tag (or, for `fix` and `mirror`, every
album's screen), and `q` quits with nothing written. `-n` shows the
screen and stops, exiting 3 if there are changes, and `-y` applies
without asking. Without a terminal and without `-y`, a command with
changes exits 1 rather than apply them. `turnip COMMAND
--help` has the details.

## Commands

- `init --library` marks the library root, which `import`, `rename`,
  `fix`, and `mirror` need; `init --mirror NAME` marks a mirror's.
- `import SRC` plans `fix` on a rip outside the library, copies it into
  the library with verified copies, checks the copy still matches what
  you approved, then fixes it and moves it into place. `--move` removes
  the rip afterwards, and `--no-compress` leaves the copy compressed as
  the rip was. Running it again redoes an interrupted import. An album
  whose audio is already in the library, where its tags or the release
  put it, is an error and the rip is left alone.
  Its change screen also lists the album-wide tags that stay as they are,
  and each track's title and, when it differs from the album artist, its
  artist, so nothing looks missing when nothing changes.
  `--disc-per-folder` imports a rip split into folders (`CD1/`, `CD2/`)
  as one album: each folder is a disc, in name order, when the tags
  don't say, the tracks land in the album directory, and each folder
  keeps its logs and cues.
- `fix [PATH...]` brings every album under the root, or under the paths,
  up to date: `tag`, `art`, `gain`, `compress`, and `rename` together,
  with one write per file before compressing. An album is a directory
  with audio and a `turnip.toml`, and is tagged against the release it
  names; a directory with audio but no `turnip.toml` is listed and left
  for `tag` to adopt. One screen lists every album with changes. An album unchanged since fix last left it
  is not read again (`--full` reads it). An album outside the root is
  moved into it. `--no-compress` leaves compression out.
- `tag DIR` makes the tags match the release, plus any overrides in
  `turnip.toml`. The release is `--release`, else the one `turnip.toml` or
  the tags name, else a MusicBrainz search. `--release` and the prompt
  take a release's ID or its musicbrainz.org URL; the prompt also takes a
  release group's, and lists its releases. Artists get their MusicBrainz
  names, except its placeholders such as `[theatre]` or `[unknown]`, which
  get the name the release credits ("Company"). Tags outside
  `tags.fields` are removed. `--local` tags without a release, `--keep FIELDS` keeps
  current values as overrides, and `--write-toml` only writes a new
  `turnip.toml` to edit.
- `rename DIR` renames the files and moves the album to its path under
  the library root. Every conflict is found before anything moves.
- `gain DIR` measures ReplayGain with `rsgain` and writes the tags.
  Measurements are cached by the audio, so renames and retags never cost
  a re-measure.
- `art DIR` makes `cover.jpg` or `cover.png` the album's cover and embeds
  it in every file, removing other pictures. Without one, it picks the
  largest of the album's images, the embedded covers, and the Cover Art
  Archive's.
- `compress DIR` encodes the files again with flac and
  `helpers.flac_args` (`-8` by default), keeping each copy only if its
  audio is smaller and its audio, tags, and pictures are the same. The
  size each file settles on is cached by its audio, so a file is only
  encoded again when its audio changes.
- `mirror` keeps a mirror in sync: an MP3 (lame `-V 0` by default) for
  each FLAC in the library, and a copy of each MP3, never encoded again,
  at the same path under the mirror's root, with the same tags and
  ReplayGain, and the cover embedded or as `cover.jpg`.
  It only encodes new audio or new settings: a tag change is a retag, a
  renamed file or moved album a move. Directories whose album is gone are
  removed, and files the mirror did not write are left alone. A directory
  with audio but no `turnip.toml` is listed, and its copy left as it is. An album
  whose files are as they were at the last sync is not read again
  (`--full` reads it). `--mirror NAME` syncs another mirror.
- `inspect DIR|FILE` prints each audio file's format, audio ID, tags,
  and pictures, then a `[track]` table of its values to paste into
  `turnip.toml`. For a directory, what every file shares comes first.
- `doctor` checks the config, that `flac`, `rsgain`, and `lame` run, and
  that the roots hold their markers.

## turnip.toml

Every album has a `turnip.toml`: `import` and `tag` create one, with a
table for every track, and its `mb_release` is the album's release.
`tag --write-toml` writes one without touching the tags. Set a field under `[album]` or a track's
table to override it, and delete the line to follow MusicBrainz again.
`title`, `number`, and `lyrics` differ by track, so only a track's
table sets them.
`genre`, `lyrics`, and `comment` come only from here.

```toml
mb_release = "7e2d1c3a-..."

[album]
genre = "Jazz"

[track."60303ae22b998861bce3b28f33eec1be"]   # 03. Blue in Green
composer = "Bill Evans"
```

A `path` table in `[album]` or a track's table sets what the path
template sees instead of the tag, for a name that transliterates badly
or is too long for a file name. The tags keep the real text:

```toml
[album]
path.album = "Cross"         # the folder; ALBUM stays ✝

[track."60303ae22b998861bce3b28f33eec1be"]   # 01. ★
path.title = "Blackstar"
```

Tracks are keyed by their audio (the FLAC STREAMINFO MD5, or for an MP3
the MD5 of its audio frames), so the file
keeps working through renames and retags. Turnip writes the file only
when it creates it, or when you save from `e`; after that it is yours.
To change the release, set `mb_release`.

`featured_artists` and `duration_tolerance` at the top of an album's
`turnip.toml` override the config's for that album, when MusicBrainz credits
a guest on every track or a rip's lengths differ from the release's:

```toml
mb_release = "7e2d1c3a-..."
featured_artists = "none"    # "artist", "title", or "none"
duration_tolerance = "10s"
```

On the change screen, `e` opens `turnip.toml` with `#=` lines under
`[album]` and each track's table: what each field resolves to now, and
MusicBrainz's value for one you override. Uncomment one (delete the
`#= `) to override it. Saving removes every `#=` line outside a
multi-line string, so don't start your own comments with `#=`. Each `[track]` heading is labelled with
its file's name after `fix`, and turnip sets those labels whenever it
writes the file.

A local album (`mb_release = ""`, from `tag --local`) has no release, and
its `turnip.toml` holds every value. A file added later keeps its own
tags until it has a table. On the change screen, `e` opens `turnip.toml`
with a table added at the end for each such file, which saving keeps;
`turnip inspect FILE` prints one to paste in by hand.
`gain = "track"` and `art = "track"` switch those tools from album to
per-track mode.

## Configuration

The config lives at `$XDG_CONFIG_HOME/turnip/config.toml`, or `--config`.
It is optional, and anything it leaves out comes from the defaults in
`internal/config/default.toml`. The default path replace rules drop the
characters Windows and SMB clients reject (`*NSYNC` becomes `NSYNC`),
turn double quotes into `'` and slashes into `-`, and trim spaces and
dots from both ends; a name they leave empty becomes `_`.

```toml
[paths]
root = "~/music"          # where rename, fix, and import put albums

[tags]
fields = ["album", "albumartist", "title", "artist", "date"]  # the tags to keep
featured_artists = "title"  # "Song (feat. B)" by "A"; "none" drops it; default "artist": "A feat. B"

[import]
move = true               # remove what import copied from the rip; --copy keeps it
exclude_sidecars = ["*.m3u", "*.m3u8", "*.cue"]  # non-audio files import leaves

[musicbrainz]
duration_tolerance = "10s"  # flag tracks this far off the release; default "3s"

[mirrors.default]         # what `turnip mirror` syncs
root = "/mnt/player/Music"  # must exist and be marked, with init --mirror
lame = ["-V", "0"]        # lame's arguments
art = "embed"             # "file" for cover.jpg, "both", or "none"
art_max = 500             # the cover's longest side

[mirrors.car]             # turnip mirror --mirror car
root = "/mnt/usb/Music"
lame = ["-V", "2"]
```

Every flag also reads `TURNIP_<FLAG>` from the environment.

## Development

The Nix dev shell (loaded by direnv) provides Go, `flac`, `rsgain`, and
`lame`.

```sh
just build   # tmp/turnip
just test
just lint
just fmt
```

Test audio is generated with `flac` during the tests; nothing is copied
from a real library.
