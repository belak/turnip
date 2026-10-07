# Turnip agent notes

Turnip is a Go replacement for beets. Behavior is defined by the spec and
nothing else:

- Spec: `~/Code/ai-research/beets-replacement/turnip-implementation-spec.md`
- How to work through it: `~/Code/ai-research/beets-replacement/turnip-implementation-prompt.md`

Read both before changing behavior. Work one build step per session, record
spec ambiguities in `SPEC-GAPS.md` instead of inventing behavior, and do not
edit anything under `~/Code/ai-research` or `~/.dotfiles`.

## Layout

- `cmd/turnip` - entrypoint
- `internal/cli` - ff/v4 commands and exit codes
- `internal/config` - TOML loading, validation, embedded `default.toml`
- `internal/meta` - field registry and desired album/track metadata
- `internal/paths` - Expr path rendering and post-processing; golden
  tests in `testdata/render.golden` (`just golden`, then review the diff)
- `internal/tags` - TagLib reader
- `internal/scan` - album directory discovery
- `internal/inspect` - reads an album directory into metadata
- `internal/doctor` - environment checks
- `internal/fixture` - test FLAC generation with `flac`

## Rules

- Use the justfile recipes (`just test`, `just lint`, `just build`,
  `just generate`) instead of calling `go` directly.
- No cgo, no ORM, no Cobra. The stack is ff/v4, go-toml/v2, expr-lang/expr,
  ncruces/go-sqlite3, sqlc, `github.com/belak/x/migrate`, and
  `go.senan.xyz/taglib`.
- Test audio is generated in tests with `flac`, never copied from the real
  library. MusicBrainz tests use recorded responses.
- The real library (`/mnt/amarant/media/Music Lossless` on freya) is off
  limits without asking first, every session.
- When `go.mod` or `go.sum` changes, run `nix build` and update
  `vendorHash` in `flake.nix`.
