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

Build steps 1 and 2 are done. Turnip keeps a catalog in
`$XDG_DATA_HOME/turnip/turnip.db` and can take in the existing master and
keep it in line with the config. There is no MusicBrainz support yet, so
every album is imported as-is from its own tags.

```sh
turnip doctor --init-root /path/to/master   # mark the master root once
turnip import --dry-run /path/to/master     # preview the in-place import
turnip import /path/to/master               # review and import each album
turnip reconcile                            # arm the config gate
turnip status                               # what to run next
```

- `import PATH...` finds uncatalogued album directories inside the master
  and proposes each one: tag changes (stripping tags outside the registry),
  renames, ReplayGain measurement with rsgain, the cover, and every
  sidecar. An approved album is catalogued and its files are rewritten in
  place. Without MusicBrainz every album needs review, so `--apply` skips
  them.
- `reconcile [QUERY]` makes master files match desired state after a config
  change or an interrupted run. Outside edits are conflicts: pin the file's
  value, overwrite it, or skip the album.
- `show QUERY [--check]` prints each album's pinned, desired, and file
  values. `status` summarizes the catalog from cached state.
- `doctor` checks helpers, roots and their markers, NFS options, the lock,
  and the database; `--scan [PATH]` records uncatalogued, missing, and
  changed files; `--init-root ROOT` creates or enrolls a root marker.

Writing commands prompt on a terminal and otherwise need `--dry-run` or
`--apply`. Every file write is staged under `<root>/.turnip/staging/`,
verified, and renamed into place, and an interrupted run is finished by the
next `reconcile`. Queries are Expr expressions over desired metadata, such
as `'albumartist contains "Doyle" && year >= 2015'`; see `turnip show
--help`.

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
