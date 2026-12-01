# Turnip agent notes

Turnip is a Go replacement for beets. Behavior is defined by the spec and
nothing else:

- Spec: `/Users/kaleb.elwert/Code/turnip/docs/handoff/turnip-v2-spec.md`
  (git-ignored, so use the absolute path from a worktree)
- Background: `docs/handoff/turnip-v2-council-memo.md`, and the older
  `~/Code/ai-research/composable-music-tools/turnip-redesign-handoff-spec.md`
  it replaces

Read the spec before changing behavior. Turnip is not in use yet, so
config, file formats, and commands change without migrations. Record spec
ambiguities in `SPEC-GAPS.md` instead of inventing behavior, and do not
edit the spec or anything under `~/Code/ai-research` or `~/.dotfiles`.

v2 is built in slices (spec section 9). Until the last one, the v1
packages `catalog`, `db`, `lock`, `scan`, `mirror`, `encode`, and `mp3`
stay in the tree, compiled and tested but unused by the CLI.

Architecture (spec section 8): stages are pure functions of values
(`inspect.Album`, `intent.Intent`, `mb.Release`, `config.Config`) that
return a plan holding edits and the screen as data; adapters do the I/O;
interfaces are small and defined where they are used. Every stage has
black-box tests with goldens and an idempotence test: applying a plan and
planning again changes nothing.

## Layout

- `cmd/turnip` - entrypoint
- `internal/cli` - ff/v4 commands, prompts, the review loop, exit codes;
  end-to-end tests, including SIGKILL crash tests that re-run the test
  binary as turnip, and as `$EDITOR` (`TestMain` in `helpers_test.go`)
- `internal/tag` - the tag stage: target choice, file-to-track mapping,
  effective fields, rematches, the turnip.toml to write, and the change
  screen; goldens in `testdata/plans.golden`; `Executor` applies a plan
- `internal/rename` - the rename stage: template paths, conflicts, swaps
  and chains, settling two names for one file; `Needs`/`Gather` read the
  filesystem facts it plans from; goldens in `testdata/plans.golden`
- `internal/gain` - the gain stage: cache keys from audio identities,
  measurement jobs, REPLAYGAIN_* tags; `Executor` measures and writes
- `internal/fix` - composes the four stages into one plan and screen,
  merges their edits into one write per file; `Executor` applies in the
  spec's order; tests for idempotence and that fix's plan equals the
  standalone stages'
- `internal/importer` - import's copy flow around fix: staging under the
  root, sidecar selection, verified copies, "already imported", comparing
  the copy's plan with the source's, `--move`
- `internal/retag` - staged, verified selective writes to album files
- `internal/cache` - `$XDG_CACHE_HOME/turnip`: releases and later gain
  and art
- `internal/config` - TOML loading, validation, embedded `default.toml`
- `internal/glob` - `**` path globs for sidecar and mirror filters
- `internal/meta` - field registry and per-track field values: from
  MusicBrainz, from tags, derived, and as file tags
- `internal/paths` - Expr path rendering and post-processing; golden
  tests in `testdata/render.golden` (`just golden`, then review the diff)
- `internal/db` - migrations (`migrations/`), sqlc queries (`queries/`),
  generated code in `dbq/` (`just generate`)
- `internal/intent` - `turnip.toml`: parsing and validation, entries keyed
  by audio identity, field resolution, rendering, the file and its
  backups; golden output in `testdata/render.golden`
- `internal/catalog` - v1: loads and records albums (removed in v2)
- `internal/review` - the change screen: grouping, word diff, code-point
  notes, colors; golden output in `testdata/screen.golden`
- `internal/mirror` - v1, removed in v2: plans and applies `mirror NAME`: encode or copy,
  retag, move, cover.jpg, ReplayGain on the mirror's files, and deletes of
  everything else in the root
- `internal/encode` - the fixed probe, format gate, decode, encode stages,
  encode keys, WAV reading, and the decoded-duration check
- `internal/mp3` - the MPEG frame hash that proves a retag kept the audio
- `internal/helper` - helper lookup and versions
- `internal/mb` - MusicBrainz client, Cover Art Archive fronts, rate
  limiter, and release JSON
- `internal/match` - track mapping, filename hints, candidate ranking
- `internal/fsafe` - containment, symlink refusal, staging, verified copies
- `internal/lock` - the single-writer flock
- `internal/art` - the art stage: the cover file, candidates, embedding,
  track mode; the image policy; the Cover Art Archive through the cache
- `internal/flac`, `internal/rsgain` - helper wrappers (rsgain in album
  or track mode, scan only)
- `internal/crash` - crash points for hard-kill tests
- `internal/tags` - TagLib reader and writer, including the selective
  `Update` that replaces one family (text, ReplayGain, pictures) at a time
- `internal/scan` - album directory discovery
- `internal/inspect` - reads an album directory into an `Album`: audio
  files with tags, audio identity, durations, and pictures
- `internal/doctor` - helper checks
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
  `internal/cli/mbfake_test.go` that also serves Cover Art Archive fronts.
  Every CLI test points at a fake or dead URL, so none reaches the real
  service. The one checked-in
  image, `internal/art/testdata/progressive.jpg`, is a synthetic gradient
  made with `cjpeg -progressive`, since Go cannot encode progressive JPEG.
- The real library (`/mnt/amarant/media/Music Lossless` on freya) is off
  limits without asking first, every session.
- When `go.mod` or `go.sum` changes, run `nix build` and update
  `vendorHash` in `flake.nix`.
