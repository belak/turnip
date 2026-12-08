# Turnip agent notes

Turnip is a Go replacement for beets. The code and its tests define its
behavior. `README.md` is the user's introduction, not a full reference: a
change to what a new user does or sees updates it in the same commit, and
the details live in each command's `--help`. When the right behavior is
unclear, ask rather than invent it.

Background on the design, out of date in places (git-ignored, so use
these paths from a worktree; they are not on every machine):

- The v2 spec: `~/Code/turnip/docs/handoff/turnip-v2-spec.md`, and
  `docs/handoff/turnip-v2-council-memo.md`
- The older
  `~/Code/ai-research/composable-music-tools/turnip-redesign-handoff-spec.md`
  they replace

Turnip is not in use yet, so config, file formats, and commands change
without migrations. Do not edit anything under `~/Code/ai-research` or
`~/.dotfiles`.

There is no database, lock, or registry. The stage commands work on one
album directory; `fix` runs the stages over every album (a directory
with `turnip.toml`) under the root (or the paths given), and `mirror` syncs an MP3 copy of the whole
library, keeping what it needs to know in the MP3s' own tags. Both skip
albums unchanged since they last left them (`internal/snapshot`).

Architecture: stages are pure functions of values
(`inspect.Album`, `intent.Intent`, `mb.Release`, `config.Config`) that
return a plan holding edits and the screen as data; adapters do the I/O;
interfaces are small and defined where they are used. Each stage has the
same shape: `Load` reads what it plans from into its `Input`, `Make`
plans, and `Apply(ctx, plan)` (on an `Executor` when it needs one)
writes. turnip.toml is parsed once per text into an `intent.Intent`,
which keeps the text for writing back. Every stage has
black-box tests with goldens and an idempotence test: applying a plan and
planning again changes nothing.

## Layout

- `cmd/turnip` - entrypoint
- `internal/cli` - ff/v4 commands, prompts, the review loop, the progress
  display (`retag.Progress`), exit codes; library-wide fix in
  `fixlib.go` (plan every album, one screen, plan each again and apply
  it if its screen is the one approved);
  end-to-end tests, including SIGKILL crash tests that re-run the test
  binary as turnip, and as `$EDITOR` (`TestMain` in `helpers_test.go`)
- `internal/tag` - the tag stage: target choice, file-to-track mapping,
  effective fields, the turnip.toml to create, and the change screen;
  `Load` reads the release through the cache; `Executor` applies a plan;
  goldens in `testdata/plans.golden`
- `internal/rename` - the rename stage: template paths, conflicts, swaps
  and chains; `Load` reads the filesystem facts it plans from; `Executor`
  applies a plan; goldens in `testdata/plans.golden`
- `internal/gain` - the gain stage: cache keys from audio identities,
  measurement jobs, REPLAYGAIN_* tags; `Executor` measures and writes
- `internal/fix` - composes the five stages into one plan and screen
  (`Load` reads what rename, gain, art, and compress need after tag's
  plan, `Make` plans them), merges their edits into one write per file;
  `Executor` applies in order (turnip.toml, ReplayGain measured, cover,
  one write per file, compression, renames); tests for idempotence and
  that fix's plan equals the standalone stages'
- `internal/compress` - the compress stage: encodes FLAC files again
  with `helpers.flac_args`, keeping a copy only if its audio is smaller;
  the size each settles on is cached by audio identity and arguments;
  goldens in `testdata/plans.golden`
- `internal/importer` - import's copy flow around fix: staging under the
  root, sidecar selection, verified copies, "already imported", comparing
  the copy's plan with the source's, `--move`. `Same` compares whole
  screens, so a stage's screen must read the same planned on the copy,
  which lacks the rip's cover files and art's image (see `art.Image.Over`)
- `internal/mirror` - the mirror stage: per album, `Make` maps each FLAC
  to the MP3 that records its audio identity (`TURNIP_MIRROR_SOURCE`)
  and encode settings, and each library MP3 to a copy (encoder `copy`),
  and plans encodes, copies, retags, moves, removals, and
  the cover; `Syncer` plans the whole library, with the directories whose
  album is gone; `Executor` applies a sync step by step across albums,
  encoding in parallel; `Snapshots` (over `internal/snapshot`) skip
  albums whose entries' stats are as when last in sync; goldens in
  `testdata/plans.golden`
- `internal/retag` - staged, verified selective writes to album files
- `internal/cache` - `$XDG_CACHE_HOME/turnip`: releases, gain
  measurements, Cover Art Archive listings and images
- `internal/config` - TOML loading, validation, embedded `default.toml`
- `internal/glob` - `**` path globs for the sidecar filter
- `internal/meta` - field registry and per-track field values: from
  MusicBrainz, from tags, derived, and as file tags; `Detail` marks the
  bookkeeping fields the change screen only counts
- `internal/paths` - Expr path rendering, with turnip's fields
  (`tracknumber`, `track_artist`, ...) and functions (`fallback`, `wrap`,
  `paren`, `pad`), and post-processing; golden
  tests in `testdata/render.golden` (`just golden`, then review the diff)
- `internal/intent` - `turnip.toml`: parsing and validation, entries keyed
  by audio identity, `path` tables (what rename's template sees over the
  tags, `PathLayers`), rendering a new file (turnip never rewrites one,
  only relabels the `[track]` headings, `Relabel`), and the editor's
  `#=` hints under each table (`WithHints`, `StripHints`);
  golden output in `testdata/render.golden`
- `internal/review` - the change screen: what the default screen shows
  and what only `v` (`Options.All`) does, grouping, DROPPED, the STEPS
  each stage previews, word diff, code-point notes, colors; golden output
  in `testdata/screen.golden`; the library screen mirror shows, in
  `testdata/library.golden`
- `internal/helper` - helper versions, for doctor
- `internal/mb` - MusicBrainz client (lookup, search), Cover Art Archive
  listings and images, rate limiter, release JSON, release ID parsing
- `internal/match` - track mapping, filename hints, candidate ranking
- `internal/fsafe` - verified copies, no-clobber publishing (a checked
  rename where the filesystem lacks a no-replace one, as NFS does)
- `internal/art` - the art stage: the cover file, candidates, embedding,
  track mode; the image policy; the Cover Art Archive through the cache
- `internal/flac`, `internal/rsgain`, `internal/lame` - helper wrappers
  (rsgain in album or track mode, scan only; lame encoding raw PCM from
  flac, and the formats it takes)
- `internal/mp3` - an MP3's audio identity: the MD5 of its MPEG frames
- `internal/crash` - crash points for hard-kill tests
- `internal/tags` - TagLib reader and writer, including the selective
  `Update` that replaces one family (text, ReplayGain, pictures) at a time
- `internal/inspect` - reads an album directory into an `Album`: audio
  files (FLAC, and MP3 for lossy-only tracks), and with
  `Options.AnyDiscFolder` those in its folders as discs, with tags,
  audio identity (`Options.Identity`, by format), durations, and
  pictures; `Albums` walks a root for album directories (audio and
  `turnip.toml`), and lists those with audio but no `turnip.toml` as
  untracked
- `internal/snapshot` - the stat (size, mtime, ctime, inode) of
  directories' entries when a command last left an album settled, cached
  so a library-wide command skips untouched albums without reading them
- `internal/doctor` - helper and root-marker checks
- `internal/marker` - `.turnip-library` and `.turnip-mirror`, which mark
  the roots so an unmounted share is refused rather than written into
- `internal/fixture` - test FLAC, MP3, and image generation
- `internal/testkit` - helpers shared by tests: `Golden` (`-update`), the
  MusicBrainz `Release` builder, `File`/`Album`/`ApplyEdits`

## Rules

- Handoff, plan, and review documents live in `docs/handoff/`, which git
  ignores. Keep scratch review reports in runtime-managed artifact
  directories, not in the repo root.
- Use the justfile recipes (`just test`, `just lint`, `just build`,
  `just golden`) instead of calling `go` directly.
- Run `just check` before every commit: it runs `go generate` (nothing
  generates today), `just fmt --ci` (fails on any file treefmt would
  change, non-Go files included), `just lint`, and `just test`.
- No cgo, no ORM, no Cobra. The stack is ff/v4, go-toml/v2, expr-lang/expr,
  and `go.senan.xyz/taglib`.
- Test at the lowest layer that owns the behavior. Stage packages hold the
  cases and goldens; `internal/cli` tests only wiring: one happy path and
  idempotent re-run per command, usage and exit codes, the review loop
  (`review_test.go`, with a stub plan), prompts, and crash points.
- Test audio is generated in tests with `flac`, never copied from the real
  library. MusicBrainz tests use responses in the service's JSON format:
  `internal/mb/testdata/release.json`, and a local fake server in
  `internal/cli/mbfake_test.go` that also answers searches and serves
  Cover Art Archive listings and images.
  Every CLI test points at a fake or dead URL, so none reaches the real
  service. The one checked-in
  image, `internal/art/testdata/progressive.jpg`, is a synthetic gradient
  made with `cjpeg -progressive`, since Go cannot encode progressive JPEG.
- The real library (`/mnt/amarant/media/Music Lossless` on freya) is off
  limits without asking first, every session.
- When `go.mod` or `go.sum` changes, run `nix build` and update
  `vendorHash` in `flake.nix`.
- Config sections group related settings; do not add a section for a
  single setting.
- Output is ASCII: `->`, `...`, ` | `, `x` in sizes, `[  OK  ]` and
  `[FAILED]` for progress. Tag values and the code-point notes show their characters as
  they are.
