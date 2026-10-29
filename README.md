# Turnip

Turnip manages a FLAC master library and its mirrors. It replaces beets
for one specific library: one SQLite database holds every track's metadata,
with each field marked as following MusicBrainz or overridden, and the
files on disk are written from it.

It is being reworked against the redesign spec in the ai-research repo
(`composable-music-tools/turnip-redesign-handoff-spec.md`). This project is
vibecoded and meant for personal use, so support is limited.

## Status

Phases 1 to 4 of the redesign are done: the database schema, config,
metadata model, `import`, `fix`, and `edit`. `mirror` and `fix --refresh`
come in the following phases.

```sh
turnip import /path/to/master        # take in the existing master in place
turnip import ~/rips/kind-of-blue    # match, review, copy in, fix
turnip edit ~/music/Artist/Album     # correct metadata in $EDITOR
turnip fix                           # make every file match the library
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
  in place. A template path that exists is an error, and albums already
  imported are skipped. Without a terminal, only albums with a release ID
  where every file maps are imported.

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
- `fix [-n] [PATH...]` makes each album's files match the database: tags
  written exactly (every other tag removed), files and the album directory
  renamed to the template, the front cover embedded from `cover.jpg` or
  `cover.png` (at most 1024×1024), and ReplayGain measured for tracks
  without it. Other files in the album directory move with it. An album
  whose files are gone shows as missing, and applying drops it. A PATH is
  an album directory or any file in it; none means the whole library.
  Each album with changes shows the change screen and waits for `[a]
  apply`, `[e] edit`, `[q] quit`, or `[v] show all`; `-n` shows the
  screens only.
- `doctor` checks helpers, roots, NFS options, the writer lock, and the
  database.

The database lives at `$XDG_DATA_HOME/turnip/turnip.db`, or wherever
`--db` or `TURNIP_DB` points.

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
