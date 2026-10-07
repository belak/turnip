# Spec gaps

Places where the implementation spec was ambiguous or silent, with the
section and what was needed. Resolved entries record the decision until the
spec itself is updated. Entries the spec has since adopted word for word
are listed briefly at the end.

## Resolved

**Length limits** (Path expression environment). Decided: the 200-byte
limit counts UTF-8 bytes of each component, with the extension on the
filename, as beets' `truncate_path` does. The 240-character budget counts
code points of the root-relative path, extension included.

**Default config and the user file** (Configuration). The spec asks for a
built-in default that ports the beets rules but does not say how a user
file combines with it. Decided: the user file is decoded over the embedded
default; any key it sets replaces the default, and a list it sets replaces
the whole list. The file must state `schema` itself. A minimal config is
`schema = 1` plus `library.master`.

**Duplicate beets tags** (Field registry). Every master track carries
mediafile's alternate names: `ALBUM ARTIST`, `ALBUM_ARTIST`, `DISC`,
`DISCC`, `TRACK`, `TRACKC`, `YEAR`, and on most tracks
`REPLAYGAIN_REFERENCE_LOUDNESS`. Decided: strip them on write as the spec
says; only each field's canonical tag is written.

**Lyrics tag** (Field registry). 34 master tracks hold lyrics only in
`UNSYNCEDLYRICS`, which mediafile also writes. Decided: `lyrics` reads
`LYRICS`, then `UNSYNCEDLYRICS`; writes use `LYRICS`. Synced lyrics (ID3
`SYLT`, LRC) are out of scope.

**Embedded art without a cover file** (Metadata conventions, Art). The spec
says a rip without a cover-named image gets no cover, which for an
in-place import would strip embedded pictures the import snapshot does not
keep. Decided with Kaleb in step 2: the first embedded front cover is
extracted as the album's `cover.<ext>` (the art policy applies), and the
embedded copy is derived from that file. Each transform returns its input
unchanged when it already satisfies the policy, so nothing is re-encoded
twice.

**Embedded pictures other than the front cover** (Art). Decided for step 2:
only the first front-cover picture is managed. Back covers, booklet pages,
and other picture types are left as they are. See the open question below.

**Cover changed outside Turnip** (File safety, reconcile). Turnip keeps no
copy of the cover's old bytes, so it cannot offer Overwrite. Decided: a
changed cover file is taken as the album's new cover and reported, then the
policy applies to it. This also makes a crash between rewriting the cover
and recording it recover without a conflict. A missing cover blocks the
album, as a missing master file does.

**Sidecars in an in-place import** (import, Sidecars). Decided: the
`[sidecars]` patterns match the file name case-insensitively; `exclude`
wins over `pair`, which wins over `copy`. A `.lrc` with no track of the
same stem is catalogued as a plain sidecar. Files matching no pattern, and
excluded ones, are listed in the proposal, left in place, and not
catalogued, so they stay behind if the album moves. A catalogued sidecar
that goes missing is dropped from the catalog by the next applied reconcile.

**In-place import ordering** (Interruption). Import is the exception that
commits after its directory rename, but an in-place import has no rename.
Decided: it measures, publishes any extracted cover, commits the catalog,
then writes files in place under the normal roll-forward rules, so a crash
after the commit leaves a catalogued album that `reconcile` finishes.

**Retag plus rename** (File safety). Decided: a file that needs both is
retagged in place (staged, verified, renamed over itself, recorded), then
moved (renamed, verified, recorded). Each step is atomic and recorded on
its own, so a hard kill between any rename and its record recovers through
"observed equals desired" or the audio-identity check. The precondition
reread also runs before a rename.

**Outside edits that agree with desired state** (reconcile). A file whose
outside edits all equal the desired values is not a conflict; it is
retagged for whatever else differs. Conflicts compare whole tag maps, so a
tag added outside the registry is a conflict too; it, the embedded cover,
and non-editable fields offer only Overwrite or Skip album.

**`--init-root` with no marker but a known root** (Roots). The spec covers
a marker present with or without a catalog root. Decided: with no marker
and a catalog root of that kind already recorded, it refuses, since a new
marker would reinterpret catalog paths against another tree.

**Step 2 interaction** (import). Without MusicBrainz, the review offers
**Import this album** or **Skip**; Edit, Different match, and As-is arrive
with steps 3 and 4. Every album is as-is, so `import --apply` skips them all
and exits 1. `reconcile` asks about each conflict field, then asks once to
apply the whole proposal. Prompts read line answers on stderr/stdin (no
Huh forms yet); Ctrl-C at a prompt cancels the run.

**Dry-run exit code** (Exit codes). Decided: `--dry-run` exits 1 when the
proposal has albums that would be blocked or skipped, and 0 otherwise.

**COMPILATION false** (Field registry). beets wrote `COMPILATION=0` on every
track. Decided: write `COMPILATION=1` only when true and omit it otherwise,
per Picard, so the in-place import strips the zeros.

**Writer lock for doctor** (Single writer). Decided: `doctor --scan` and
`doctor --init-root` take the writer lock, since both write the catalog.
Plain `doctor`, `show`, and `status` do not.

**Analysis settings key** (State). Decided: a fixed string naming rsgain,
ReplayGain 2, -18 LUFS, sample peak, and album mode. It does not include
the rsgain version, so upgrading rsgain does not re-measure the library.

**Schema** (State). The sketch's `file_state` is folded into `tracks` and
`assets` (one row per file holding applied and observed state).
`import_sources`, `snapshots` (MusicBrainz), `mb_cache`, and `outputs` are
left to the steps that need them; migrations add them then.

**Mount points** (Roots). The spec now says whether a root is a mount point
does not matter. `doctor` reports it as information only, and
`--init-root` accepts any configured root directory.

**Cover selection** (Art). The spec now says cover names match the whole
stem case-insensitively, so the default `cover_names` dropped the
capitalized duplicates ported from beets.

## Open

**External versus embedded art, JPEG versus PNG** (Art). Kaleb is not sure
whether the external `cover.<ext>` or the embedded picture should be the
preferred copy, or whether JPEG or PNG makes more sense for the master
cover. Implemented as the spec says: the file is the source, PNG stays PNG,
and embedded art is a baseline JPEG. A question for the research notes.

**Other embedded picture types** (Art). Back covers, booklet scans, and
similar pictures use standard FLAC/ID3 picture types. Kaleb would like them
extracted when present but is unsure how they would round-trip (file names,
re-embedding, export). Left untouched for now.

**Edition suffixes for new collisions** (Path expression environment). The
spec leaves which field fills the brackets to the path-model trial. Until
then an album whose desired directory collides, after case folding, with
another album's is blocked with "an edition suffix is needed". Suffixes
beets' `aunique` already wrote are recorded at in-place import.

**Featured artists for as-is albums** (Metadata conventions). Moving
featured artists into the title needs MusicBrainz artist credits, so it does
not apply to as-is albums. The setting is still part of the policy hash.

**Filename hints** (import). Parsing titles and numbers from file names is
a matching hint, so it waits for MusicBrainz matching in step 4. Until then
a file with no title or track number blocks its album with a path error.

**MusicBrainz IDs on as-is albums** (import, as-is). Files beets matched
carry `MUSICBRAINZ_*` tags. An as-is import keeps them in the tags (they are
on the allowlist) but the album is not "matched". Linking it later means
`forget` and re-import with `--release`, per the v1 scope, unless step 4
adds a way to match a catalogued as-is album.

**Case-only directory renames** (File safety). On a case-insensitive
filesystem, moving files into a directory whose name differs only in case
keeps the existing directory's case; the catalog records the desired
spelling, which resolves to the same directory. Case-sensitive filesystems
(freya's NFS share) are unaffected.

**`doctor --scan` scope** (doctor). Step 2 scans the master only. Profile
roots have no owned outputs until export (step 5).

## Adopted by the spec

These step 1 decisions now appear in the spec as implemented: all eight
beets built-in replace rules appended after the ported ones; `discs` as the
highest disc number for unmatched albums, with `show` marking the
difference; `edition_suffix` including its leading space; exact,
case-sensitive `Various Artists`; `pad(year, 4)` keeping `(0000)`; the most
common non-empty value for album fields across tracks; the fixed database
path; profile defaults `encoder_args = ["-V0"]` and `art_max = 500`; and
the RE2 regex dialect.
