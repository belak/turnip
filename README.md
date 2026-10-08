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

Build steps 1 to 5 are done. Turnip keeps a catalog in
`$XDG_DATA_HOME/turnip/turnip.db`, matches albums to MusicBrainz, copies
new rips into the master or takes in the existing master in place, keeps
it in line with the config, pins corrections made in an editor, refreshes
matched albums from MusicBrainz, and exports the MP3 tree.

```sh
turnip doctor --init-root /path/to/master   # mark the master root once
turnip import --dry-run /path/to/master     # preview the in-place import
turnip import /path/to/master               # review and import each album
turnip reconcile                            # arm the config gate
turnip import ~/rips/kind-of-blue           # match, review, copy in
turnip edit 'album == "Kind of Blue"'       # pin corrections in $EDITOR
turnip refresh                              # pick up MusicBrainz edits
turnip doctor --init-root /srv/music-mp3    # mark the MP3 root once
turnip export mp3                           # bring the MP3 tree up to date
turnip status                               # what to run next
```

- `import [--release MBID] PATH...` matches each album to a MusicBrainz
  release: `--release`, then the release ID in its tags, then (for a new
  rip) a ranked search. The review lists the candidates, every file's
  disposition (mapped, local track, skipped, sidecar, left behind), and
  the tag and path changes, then offers Import this album / Edit /
  Different match / As-is / Skip. Under the master root an album is
  imported in place, and each field where the files differ from
  MusicBrainz asks whether to keep the file's value as a pin. Elsewhere
  the album is built in `<master>/.turnip/staging/`, verified, and
  published with one rename; the source is never changed, and importing
  it again is skipped. `--apply` imports only albums matched by a release
  ID with every file mapped and, in place, nothing that differs.
- `refresh [QUERY]` fetches matched albums' releases one by one at the
  MusicBrainz rate limit and shows what changed upstream, offering to
  unpin pins upstream now agrees with. Apply accepts the new release and
  writes the files; Skip keeps the old one. A release whose track list
  changed needs a rematch: `forget`, then import again.
- `reconcile [QUERY]` makes master files match desired state after a config
  change or an interrupted run. Outside edits are conflicts: pin the file's
  value, overwrite it, or skip the album.
- `edit QUERY` opens the selected albums' metadata as TOML in `$EDITOR`.
  Changing a value pins it, removing a name from `pinned` returns the
  field to its upstream value, and `""` pins a field empty. Invalid
  documents reopen with the errors at the top. The resulting tag and path
  changes are shown with Apply / Edit again / Discard; approved pins are
  committed, then the files are written. `edit` always needs a terminal.
- `export PROFILE` brings a profile's MP3 tree in line with the catalog,
  not the master's tags. Each track gets the cheapest operation: an encode
  (`flac -d`, then `lame` with the profile's `encoder_args`) when the
  output is missing or its audio, encoder arguments, or helper versions
  changed; a retag when only tags, art, or gain changed; a move when only
  its path changed. Albums with master art get a baseline JPEG
  `cover.jpg`, also embedded; no other files are exported. ReplayGain is
  measured on the MP3s. Albums whose audio the encoder does not take
  (anything but stereo 44.1 or 48 kHz, 16- or 24-bit) are skipped whole,
  and the export exits 1 while they remain. Outputs of forgotten albums
  are pruned with the interactive approval, or under `--apply` only with
  `--prune`; files Turnip does not own are reported and never touched.
- `forget QUERY` removes albums from the catalog, pins and all, and leaves
  their files where they are. `status` then lists their directories as
  uncatalogued, and export can prune their MP3s later. It also runs while
  the config gate is blocked, so an album whose files are lost can be
  dropped and `reconcile` can finish.
- `show QUERY [--check]` prints each album's MusicBrainz, pinned, desired,
  and file values. `status` summarizes the catalog from cached state.
  Neither contacts MusicBrainz.
- `doctor` checks helpers, roots and their markers, NFS options, the lock,
  and the database; `--scan [PATH]` records uncatalogued (in a profile,
  not owned), missing, and changed files in the master and profile roots;
  `--init-root ROOT` creates or enrolls a root marker.

Writing commands prompt on a terminal and otherwise need `--dry-run` or
`--apply`. Every file write is staged under `<root>/.turnip/staging/`,
verified, and renamed into place, and an interrupted run is finished by the
next `reconcile` or `export`. Queries are Expr expressions over desired metadata, such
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

`paths.ascii = true` transliterates every path component to ASCII (`é`
becomes `e`, `你好` becomes `Ni Hao`) in the master and every profile.
Tags keep the real text. Names that fold to the same ASCII are collisions
to resolve by hand.

MusicBrainz responses are cached in the database: import reuses them for
`musicbrainz.cache_hours` (24) and refresh for
`musicbrainz.refresh_cache_hours` (168); `--no-cache` refetches.
`policy.featured_artists` (on by default) moves featured artists into the
title, as beets' ftintitle did.

An MP3 profile needs only its root:

```toml
[profiles.mp3]
root = "/srv/music-mp3"
# encoder_args = ["-V0"]   # passed to lame
# art_max = 500            # cover.jpg and embedded art width
```

Profile settings never block master writers; changing them makes the
profile's outputs out of date for `export`.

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
