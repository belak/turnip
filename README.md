# Turnip

Turnip manages a FLAC master library and its mirrors. It replaces beets
for one specific library: one SQLite database holds every track's metadata,
with each field marked as following MusicBrainz or overridden, and the
files on disk are written from it.

It is being reworked against the redesign spec in the ai-research repo
(`composable-music-tools/turnip-redesign-handoff-spec.md`). This project is
vibecoded and meant for personal use, so support is limited.

## Status

Phase 1 of the redesign is done: the database schema, config, and
metadata model. The only command so far is `doctor`; `import`, `fix`,
`edit`, and `mirror` come in the following phases.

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
