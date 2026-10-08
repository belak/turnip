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
- `internal/cli` - ff/v4 commands, execution modes, prompts, exit codes;
  end-to-end tests, including SIGKILL crash tests that re-run the test
  binary as turnip, and as `$EDITOR` for `edit` (`TestMain` in
  `helpers_test.go`)
- `internal/config` - TOML loading, validation, embedded `default.toml`
- `internal/meta` - field registry and desired album/track metadata
- `internal/paths` - Expr path rendering and post-processing; golden
  tests in `testdata/render.golden` (`just golden`, then review the diff)
- `internal/db` - migrations (`migrations/`), sqlc queries (`queries/`),
  generated code in `dbq/` (`just generate`)
- `internal/catalog` - loads albums and computes desired state and the
  master-policy hash
- `internal/apply` - plans and executes master file changes under the file
  safety rules, recording each operation as it completes
- `internal/export` - plans and executes a profile's outputs: encode,
  retag, move, cover.jpg, output ReplayGain, ownership transfer, prune
- `internal/encode` - the fixed probe, format gate, decode, encode stages,
  encode keys, WAV reading, and the decoded-duration check
- `internal/mp3` - the MPEG frame hash that proves a retag kept the audio
- `internal/helper` - helper lookup and versions
- `internal/importer` - import discovery, match choices and proposals,
  in-place commit, and copying import through staging (`copy.go`)
- `internal/mb` - MusicBrainz client, rate limiter, cache interface, and
  release JSON
- `internal/match` - track mapping, filename hints, candidate ranking
- `internal/editdoc` - the `edit` TOML document and its pin changes
- `internal/fsafe` - containment, symlink refusal, staging, verified copies
- `internal/roots` - root markers and the root gate
- `internal/lock` - the single-writer flock
- `internal/art` - cover choice and the art policy
- `internal/flac`, `internal/rsgain` - helper wrappers
- `internal/query` - Expr album queries
- `internal/crash` - crash points for hard-kill tests
- `internal/tags` - TagLib reader and writer
- `internal/scan` - album directory discovery
- `internal/inspect` - reads an album directory into metadata
- `internal/doctor` - environment checks and `doctor --scan`
- `internal/fixture` - test FLAC and image generation

## Rules

- Handoff, plan, and review documents live in `docs/handoff/`, which git
  ignores. Keep scratch review reports in runtime-managed artifact
  directories, not in the repo root.
- Use the justfile recipes (`just test`, `just lint`, `just build`,
  `just generate`) instead of calling `go` directly.
- Run `just check` before every commit: it regenerates code, then runs
  `just fmt --ci` (fails on any file treefmt would change, non-Go files
  included), `just lint`, and `just test`. Commit anything it regenerated,
  since CI's `check-generate` fails on uncommitted generated output.
- No cgo, no ORM, no Cobra. The stack is ff/v4, go-toml/v2, expr-lang/expr,
  ncruces/go-sqlite3, sqlc, `github.com/belak/x/migrate`, and
  `go.senan.xyz/taglib`.
- Test audio is generated in tests with `flac` (and MP3s with `lame`),
  never copied from the real library. MusicBrainz tests use responses in the service's JSON format:
  `internal/mb/testdata/release.json`, and a local fake server in
  `internal/cli/mbfake_test.go`. Every CLI test points at a fake or dead
  URL, so none reaches the real service. The one checked-in
  image, `internal/art/testdata/progressive.jpg`, is a synthetic gradient
  made with `cjpeg -progressive`, since Go cannot encode progressive JPEG.
- The real library (`/mnt/amarant/media/Music Lossless` on freya) is off
  limits without asking first, every session.
- When `go.mod` or `go.sum` changes, run `nix build` and update
  `vendorHash` in `flake.nix`.
