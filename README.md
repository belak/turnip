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
