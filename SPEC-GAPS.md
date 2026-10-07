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
reread (stat, tags, art, audio identity) runs before staging, again right
before the replacing rename, and before every move, including a move
right after a retag. Directories a move empties are removed before the
move is recorded, and again when a recovered path is recorded.

**No-clobber publication** (File safety). Decided: moves and extracted
covers publish with a no-replace rename (`renameat2(RENAME_NOREPLACE)` on
Linux, `renamex_np(RENAME_EXCL)` on macOS). Where the filesystem lacks it,
as Linux NFS does, Turnip creates a hard link, which fails atomically if
the destination exists, then removes the old name; a crash between the two
leaves two names on one file, and the next run removes the old one. Only a
staged replacement of a catalogued file uses a replacing rename. Each
album's destinations are checked again when it is applied, after review.

**Conflict review** (reconcile). Decided: Pin file value keeps the pin in
memory; the album is replanned with it, using the reviewed observations of
the conflicting tracks as their baseline. A track that changes again
during the prompts is blocked, not accepted. Pins commit with any new
analysis in one transaction only when the album is applied, so declining
or Ctrl-C leaves existing pins as they were.

**Replaced audio** (reconcile). Decided: every fresh read records the
file's audio identity (decoding when STREAMINFO MD5 is zero), so a
replaced file stays blocked on later runs, and `status` lists it, until
the original audio is restored.

**Silent albums** (Metadata conventions, ReplayGain). rsgain 3.8 reports a
silent track as 0.00 dB with peak 0, and an entirely silent album's gain
as `inf`. Decided with Kaleb: an entirely silent album is almost certainly
a bad rip, so measuring it fails with that reason and the album is not
imported or written. A silent track in an audible album keeps rsgain's
0 dB.

**Cue sheets** (import). Decided: a cue's `FILE` references are resolved
from the cue's own desired location and compared with the album's desired
track paths. Each one that will not match is a proposal note, worded
differently when it matches the track today and only the rename breaks
it. Cue contents are never changed.

**Staging and markers behind symlinks** (File safety). Decided: staging is
opened component by component with `O_NOFOLLOW`, and cleared with
descriptor-relative deletes, so a symlink at `.turnip`, `staging`, or
inside it is refused instead of followed. A root marker is neither read
from nor written to a symlinked `.turnip`.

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
**Import this album** or **Skip**. Decided with Kaleb in step 3: Edit,
Different match, and As-is all arrive with step 4, where the review is
built around MusicBrainz candidates; step 3 builds `edit` on catalogued
albums only. Every album is as-is, so `import --apply` skips them all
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

**Adding a name to `pinned`** (edit). The document table does not say
what a name added to `pinned` with its value unchanged does. Decided with
Kaleb: it pins the field's current value, so `pinned` lists what will be
pinned. A name of a field that is not editable at that level is an error.

**Forget and the config gate** (Gates, forget). Every writer but
`reconcile` is gated, but a lost file makes every unscoped reconcile skip
its album, so the gate could never clear while `forget`, the documented
fix for a missing file, is refused. Decided with Kaleb: `forget` skips the
config gate. It still checks config validity, the root marker, and the
writer lock, and clears staging like any writer. It never writes master
files, so a changed policy cannot make it write the wrong thing.

**Forgotten albums in status** (forget, status). `status` reads
uncatalogued directories from the last `doctor --scan`. Decided with
Kaleb: `forget` drops scan findings for the forgotten files and records
an uncatalogued finding for each album directory, so `status` lists them
at once; the next scan replaces them. After an interrupted move leaves
an album's tracks in two directories, each gets a finding. There is no `outputs` table until
step 5, which must keep ownership rows when an album is forgotten.

**Edit document details** (edit). Choices that follow from the spec but
are not spelled out there:

- The `id` lines identify each album and track block, so a block whose
  id is missing, unknown, or repeated is an error rather than an ignored
  read-only change. Deleting a whole block changes nothing.
- Values are typed: strings and dates quoted, `disc` and `number` whole
  numbers from 1, `compilation` true or false. A changed `date` must be
  YYYY, YYYY-MM, or YYYY-MM-DD. `""` on `compilation` means false.
- The MusicBrainz IDs appear as read-only lines when present; derived
  fields (`year`, `discs`, `disc_tracks`) do not, and adding one is a
  read-only change, ignored with a warning.
- A reopened document saved without changes while it still has errors
  ends the session with exit 1, so a user who cannot fix it is not stuck
  in a loop.
- The Apply / Edit again / Discard menu defaults to Discard, as generic
  confirmations default to No; end of input discards too.
- After the editor, the edited albums are planned with fresh reads, so an
  outside edit made during the session is a conflict even when it kept
  the file's size and mtime. Conflicts follow the reconcile rules; blocked
  albums and albums skipped at a conflict keep none of their edits.
- Directory collisions are checked again after conflict choices and
  again after the approval reread, since a pinned file value can move an
  album and an album that is not applied keeps its stored pins, which
  still reserve its directory. Each dropped album can reserve another
  directory, so the check repeats until nothing more drops.
- Apply rereads every file of each album once more, then commits every
  approved album's pin changes in one transaction before writing any
  file. An album that changed since the proposal is refused before its
  pins commit; one that changes after the commit keeps its pins and is
  left for `reconcile`, like any interrupted write.
- `$EDITOR` runs through `sh -c`, so it may carry arguments, and falls
  back to `vi`. It gets the terminal, with stdout replaced by stderr when
  stdout is redirected.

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
an album with no album title or album artist, or a file with no title or
track number, is blocked with the file named.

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

**Folded names on case-insensitive filesystems** (Path expression
environment). Each destination component is compared after case and
Unicode folding with what is already in its directory. macOS's APFS folds
much of that itself (it treats `Straße` and `Strasse` as one name), so
there the exact-path check fires first; the folded check matters on
case-sensitive filesystems such as freya's NFS share.

## Adopted by the spec

These step 1 decisions now appear in the spec as implemented: all eight
beets built-in replace rules appended after the ported ones; `discs` as the
highest disc number for unmatched albums, with `show` marking the
difference; `edition_suffix` including its leading space; exact,
case-sensitive `Various Artists`; `pad(year, 4)` keeping `(0000)`; the most
common non-empty value for album fields across tracks; the fixed database
path; profile defaults `encoder_args = ["-V0"]` and `art_max = 500`; and
the RE2 regex dialect.
