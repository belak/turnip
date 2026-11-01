# Turnip

Turnip manages a FLAC master library and its mirrors. It replaces beets
for one specific library: one SQLite database holds every track's metadata,
with each field marked as following MusicBrainz or overridden, and the
files on disk are written from it.

It is being reworked against the redesign spec in the ai-research repo
(`composable-music-tools/turnip-redesign-handoff-spec.md`). This project is
vibecoded and meant for personal use, so support is limited.

## Status

The redesign is implemented except release search, which is post-MVP:
an album without a release ID in its tags is matched by pasting a release
ID or URL.

```sh
turnip import /path/to/master        # take in the existing master in place
turnip import ~/rips/kind-of-blue    # match, review, copy in, fix
turnip edit ~/music/Artist/Album     # correct metadata in $EDITOR
turnip fix                           # make every file match the library
turnip fix --refresh                 # pick up MusicBrainz edits
turnip mirror                        # how far behind each mirror is
turnip mirror mp3                    # bring the MP3 mirror up to date
```

- `import [--release ID|URL] [--local] [--move] [-n] DIR...` imports each
  album directory at or under DIR. An album is one directory whose FLAC
  files each map to a track of one release: `--release`, else the
  `MUSICBRAINZ_ALBUMID` its files agree on, else a prompt for a release ID
  or URL (or `l` local, `s` skip). Tags come from MusicBrainz and the rip's
  are discarded, with values about to be lost flagged on the change
  screen and can be kept with `[e]`; `--local` takes every field from the
  rip's tags instead. The
  cover is the largest of the rip's cover file, its embedded front cover,
  and the Cover Art Archive's. The change screen waits for `[a] apply`,
  `[e] edit tags`, `[d] different match`, `[l] local`, `[s] skip`, or `[v] show all`. An
  approved rip is copied whole (filtered by `[sidecars]`) through staging
  to its template path, recorded, and fixed; the source is never changed,
  and `--move` removes it afterwards. A DIR under the master is imported
  in place. A template path that exists is an error, as is a release
  another album already uses (a second rip of it imports local), and
  albums already imported are skipped. `-n` shows the change screens only.

- `edit PATH...` opens the selected albums as one TOML document in
  `$EDITOR`. A field equal on every track is shown once for the album,
  one that varies is listed per track. A value that differs from
  MusicBrainz is an override, marked `# MB:` with the value it replaces;
  delete the line or set it back to drop it, and `""` clears a field.
  Changing `release` rematches the album, keeping overrides that still
  differ from the new release; `release = ""` makes it local. Errors
  reopen the editor with them at the top. On save, each changed album
  shows the change screen; `[a] apply` records the edit and fixes the
  files, `[e]` edits again, and `[q]` quits without recording anything.
  The same document opens from `[e]` in `fix` and in import's review,
  where the rip's values about to be lost are offered as comments.
- `fix [-n] [--refresh[=all]] [PATH...]` makes each album's files match the database: tags
  written exactly (every other tag removed), files and the album directory
  renamed to the template, the front cover embedded from `cover.jpg` or
  `cover.png` (at most 1024×1024), and ReplayGain measured for tracks
  without it. Other files in the album directory move with it. An album
  whose files are gone shows as missing, and applying drops it. A PATH is
  an album directory or any file in it; none means the whole library.
  Each album with changes shows the change screen and waits for `[a]
  apply`, `[e] edit`, `[q] quit`, or `[v] show all`; `-n` shows the
  screens only. `--refresh` first refetches each album's release, one
  request a second, skipping those fetched within
  `musicbrainz.refresh_after` (`--refresh=all` skips none); the change
  screen then shows what MusicBrainz changed, overrides stay, and the new
  data is recorded only when the album is applied.
- `mirror [-n] [NAME]` lists the configured mirrors and how far behind
  each is, or brings NAME up to date. Tags come from the database, audio
  and the cover from the master. Each track gets the cheapest operation:
  encode (or, for `format = "flac"`, copy) when its audio or the encoder
  settings changed, retag when only tags or art did, move when only its
  path did, and delete when it left the library or the include/exclude
  filter. The cover is a baseline JPEG at most `art_max` on a side,
  written as `cover.jpg` and embedded as `art` chooses. ReplayGain is
  measured on the mirror's files. The mirror root is managed whole: any
  other file there is deleted. The summary lists counts per operation and
  every deletion, and waits for `[a] apply`, `[v] show every file`, or
  `[q] quit`; `-n` shows it only. Albums the MP3 encoder cannot take
  (anything but stereo 44.1 or 48 kHz, 16- or 24-bit) are left out and
  listed. An interrupted run resumes.
- `doctor` checks helpers, roots, NFS options, the writer lock, and the
  database.

`import`, `edit`, `fix`, and `mirror NAME` need a terminal: there is no
unattended mode. `-n` previews without one. Ctrl-C exits nonzero and keeps
whatever was already applied.

The database lives at `$XDG_DATA_HOME/turnip/turnip.db`, or wherever
`--db` or `TURNIP_DB` points. Runs with `-n` and `mirror` with no NAME
only read it, and never create or migrate it.

## Configuration

The config lives at `$XDG_CONFIG_HOME/turnip/config.toml`, or wherever
`--config` or `TURNIP_CONFIG` points. It is strict TOML: unknown keys are
errors. The file is read over built-in defaults that port the beets rules
(`internal/config/default.toml`), so a minimal config is:

```toml
schema = 1

[library]
master = "/mnt/amarant/media/Music Lossless"
```

Any key the file sets replaces the default. A list replaces the whole
default list, so setting `[[paths.replace]]` means writing out every
replace rule you want.

`paths.ascii = true` transliterates every path component to ASCII (`é`
becomes `e`, `你好` becomes `Ni Hao`) in the master and every mirror.
Tags keep the real text. Names that fold to the same ASCII are collisions
to resolve by hand.

Cached MusicBrainz releases never expire on their own;
`musicbrainz.refresh_after` (`"90d"`) sets how old one must be before a
refresh fetches it again.

A mirror needs only its root:

```toml
[mirrors.mp3]
root = "/srv/music-mp3"
# format = "mp3"                 # or "flac": copy audio as-is
# encoder = ["-V0"]              # passed to lame
# art = ["cover", "embedded"]
# art_max = 512
# include = ["**"]               # path globs, library-relative
# exclude = []
```

## Development

The Nix dev shell (loaded by direnv) provides Go, sqlc, sqlite, and the
helpers Turnip runs: `flac`, `lame`, and `rsgain`.

```sh
just build   # tmp/turnip
just test
just lint
just fmt
```

Test fixtures are generated during tests with `flac`; nothing is copied
from a real library.
