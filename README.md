# Turnip

Turnip manages a FLAC master library and a derived MP3 tree. It replaces
beets for one specific library: SQLite holds catalog identity, accepted
MusicBrainz data, and pinned corrections, and the files on disk are a
projection of that state.

It is under construction, one build step at a time, against the
implementation spec in the ai-research repo
(`beets-replacement/turnip-implementation-spec.md`).

This project is vibecoded and meant for personal use, so support is
limited.

## Status

Build step 1 (read-only) is done:

- `turnip show PATH...` finds album directories under each path and
  prints, per album, every registry field and each track's rendered path
  next to what the files hold. Rows marked `*` differ.
- `turnip doctor` checks the config, roots, `flac`/`lame`/`rsgain`, and
  the database if one exists.
- `turnip version` prints the build version.

Nothing writes files yet.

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
