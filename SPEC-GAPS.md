# Spec gaps

Places where the spec was ambiguous or silent, with the section and what
was needed. Resolved entries record the decision until the spec itself is
updated.

Turnip is being reworked against the redesign spec
(`composable-music-tools/turnip-redesign-handoff-spec.md`). Its entries come
first. The entries after them were made against the original spec
(`beets-replacement/turnip-implementation-spec.md`); each is kept, rewritten,
or dropped as the phase that touches it lands.

## Redesign

### Resolved

**Field storage** (1. Model). Every stored field of every track has a row:
its effective value and whether it is an override. Values that follow
MusicBrainz are stored too, so a refresh rewrites them and the change
screen compares stored against new. An override with no value (`""` in
edit) is a row with an empty list.

**Sidecars** (5. Fix, 3. Import). Decided with Kaleb: `[sidecars]` keeps
`enable` and becomes `include` / `exclude` globs over paths relative to the
album directory, with the same glob rules as mirror filters. The default
takes everything but `*.m3u` and `*.m3u8`. `.lrc` files are no longer paired
with their track; they move with the directory.

**Art config** (9. Art, 11. Config). Decided with Kaleb: `art.master_max`
goes, since the master cover keeps its original image. `embed_max`
(default 1024) and `jpeg_quality` stay, and `embed_max` bounds both sides.
`cover_names` stays for finding the rip's cover file.

**Root markers** (2. Removed). Decided with Kaleb: removed for the master
too, along with `doctor --init-root`. The master root is trusted as
configured.

**`doctor --scan`** (2. Commands). The spec keeps `doctor` as it is, but the
scan compared files against recorded observed state that the new model does
not keep. `fix` now shows missing albums and outside tag changes, so the
scan is dropped and `doctor` keeps its environment checks.

**Unknown albums** (3. Import). The default `paths.album` template fills an
empty albumartist or album with `Unknown Artist` / `Unknown Album`, so the
fallback is visible and configurable in the template.

**`refresh_after` format** (8. Cache). A string: a day count (`"90d"`) or a
Go duration (`"36h"`).

**Mirror defaults** (10. Mirror). `format = "mp3"`, `encoder = ["-V0"]`,
`art = ["cover", "embedded"]`, `art_max = 512`. Globs use `path.Match`
syntax per segment plus `**`; a pattern without a slash matches the file
name anywhere.

**Fix reads every file** (5. Fix). There is no cached observation of the
files: each `fix` reads the tags, pictures, and audio identity of every
selected track. A whole-library run reads every file once.

**Approval per album** (5. Fix, 6. Change screen). Each album with
changes gets its own screen and prompt; `q` stops the run, leaving later
albums unchanged. Albums with nothing to change are counted, not shown.

**Missing tracks** (5. Fix). An album whose tracks are all gone is
missing, even if its directory still holds other files. One track gone
while others remain is an error for that album: restore the file, or
delete the album directory.

**Additional files in fix** (5. Fix). `fix` moves the album directory
whole, so every other file goes with it; `[sidecars]` filters only what
import copies.

**Cover at fix** (9. Art). The largest `cover.jpg`, `cover.jpeg`, or
`cover.png` in the album directory is the cover. With none, the largest
embedded front cover across the tracks is written out as the cover file,
which then supplies the embedded copy. Choosing among a rip's cover file,
embedded art, and the Cover Art Archive stays with import.

**Interrupted moves** (5. Fix). Moves are recorded after they happen. An
album directory not at its recorded path is looked for at its template
path, and accepted there when every track is found by audio identity; a
track file not at its recorded name is looked for at its template name
the same way. The next `fix` then only records the move.

**ReplayGain per album** (5. Fix). When any track lacks gain for its
current audio, the whole album is measured, since album gain depends on
every track.

**Change screen details** (6. Change screen). The screen goes to stdout and
prompts to stderr, so `fix -n` can be piped. Colors are used when stdout
is a terminal and `NO_COLOR` is unset. Besides `MB`, `override`, and `not in
library`, reasons include `derived` (DISCTOTAL, TRACKTOTAL), `gain`, and
`art`; the front cover and other embedded pictures show as `(front cover)`
and `(other pictures)`.

**Batches** (3. Import). Each DIR is walked: every directory holding FLAC
files is one album, so `turnip import ~/rips` or the master root imports
every album under it. A directory whose subdirectories also hold FLAC
files (`CD1/`, `CD2/` inside an album) is skipped as not one directory;
disc directories with no audio beside them are separate albums.
`--release` names one release, so it needs exactly one album.

**Fitting a release** (3. Import). The rip fits when every file maps to a
track and every track has a file: by release-track ID, then recording ID,
then disc and track number with durations within 3 seconds. File names
still give a track number or title when the tags lack them, for matching
only; directory names are never read. A release that does not fit lists
the files and tracks left over and offers `[d]`, `[l]`, or `[s]`.

**Release ID in tags** (3. Import). Used only when every file has the same
`MUSICBRAINZ_ALBUMID`.

**`--local` without a terminal** (3. Import). Allowed: like `--release`,
it is an explicit choice, so it imports without prompting.

**Cover at import** (3, 9). Candidates are the rip's cover file (by
`cover_names`, top level only), the first embedded front cover, and the
Cover Art Archive front for the release; the largest by pixel count
wins, earlier on a tie. Unless it already is the rip's `cover.jpg` or
`cover.png`, it is written into the copy as `cover.<ext>`, replacing the
copy's `cover.*` files (never the source's). An in-place import never
replaces a file, so it only adds a cover to an album with no `cover.*`.

**Interrupted copy** (3. Import). The copy is published, then recorded.
When an import finds its template path holding every audio file of the
rip, by name and audio identity, and no album records it, it takes the
copy as already published and records it.

**`--move`** (3. Import). Removes the files that were copied, then the
source directory if nothing else is left; files import did not copy (an
excluded `.m3u`) stay and are reported.

**Import exit code** (3. Import). Exit 1 when an album could not be
imported for a reason other than being skipped by choice or already
imported: no release ID without a terminal, a release that does not fit,
a collision, or a failed write.

**MusicBrainz cache** (8). The MusicBrainz client keeps no response cache;
import looks a release up in the library's cache first and records it
there with the album.

**Edit document fields** (7. Edit). The document shows the registry's
editable fields: album, albumartist, albumartist_sort, genre, date,
original_date, compilation, title, artist, composer, composer_sort, disc,
and number. MusicBrainz IDs follow `release` and are not shown. Numbers
are TOML integers (strings of digits are accepted), compilation a TOML
boolean, and dates strings (a bare TOML date is accepted). An album-level
`# MB:` reads `(varies)` when the tracks' MusicBrainz values differ.
Tracks are found by `file`, so their order does not matter, but none can
be added or removed.

**Making an album local** (7. Edit). `release = ""` keeps every value,
all as overrides. Read literally, the rematch rule would drop every value
that came from MusicBrainz, since none differs from it.

**Approving an edit** (7. Edit). Nothing is recorded until the change
screen's `[a] apply`, which records the album's fields (and release)
together and then fixes its files. With several albums, each changed one
gets its own screen; `[e]` reopens the document as last saved, `[q]`
stops, leaving later albums unrecorded. An unchanged document is compared
with the one first opened.

**`[e]` outside edit** (6. Change screen). In `fix`, it opens the edit
document for that album and continues the run afterwards. In import's
review, it edits the album before anything is written, and the rip's
values about to be lost appear as commented-out lines to uncomment.

**Mirror filter paths** (10. Mirror). `include` and `exclude` match each
track's path relative to the master root, such as `Miles Davis/**`. An
album with no track left in the filter loses its cover too.

**Mirror art** (9, 10). The image comes from the album's master
`cover.jpg` or `cover.png` (the largest) and is one baseline JPEG at most
`art_max` on a side, used for both `cover.jpg` and the embedded picture.
Changing the master cover, `art_max`, or `[art] jpeg_quality` rewrites
both.

**Order of a mirror run** (10. Mirror). Deletes run first, so a file
turnip does not know about at a path it wants (after losing the database)
is deleted and then written again. Each album is then encoded in the
mirror root's staging, measured, and written, retagged, and moved.

**Interrupted mirror runs** (10. Mirror). A file's record is written just
before the file is put in place; a file that then does not match its
record is rewritten (retagged when its audio still matches). A file
moved but not recorded is found at its new path. Both resume on the next
run.

**Left-out albums** (10. Mirror). An album the MP3 encoder cannot take is
listed under LEFT OUT on every run and does not change the exit code; an
album with an error (a master file missing) exits 1. Its existing mirror
files stay.

**FLAC mirrors** (10. Mirror). `format = "flac"` copies the master file,
verified by its audio identity, then writes the library's tags and the
mirror's art; it is counted under `encode`. The audio identity stands in
for the MPEG frame hash when deciding a retag kept the audio.

### Open

**Approving a whole library** (6. Change screen). After the in-place
import, the first `fix` of the master asks once per album, about 200
times. An "apply to all remaining" key may be worth adding.

**Lyrics** (7. Edit, 12. Non-goals). Lyrics are multi-line, which edit
leaves out, so the document does not show them, and import's `[e]` cannot
keep a rip's lyrics. A library value is kept as it is. Undecided whether
lyrics are kept from the rip as an override automatically, editable as a
TOML multi-line string, or dropped.

**Multi-valued composer** (7. Edit). The edit mockup shows the MusicBrainz
composer as an array. The registry still joins composers with ", " into
one value, as beets did.

## Original spec

### Resolved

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

**Step 2 interaction** (import). Without MusicBrainz, the review offered
**Import this album** or **Skip**; step 4 added Edit, Different match, and
As-is (see below). Prompts read line answers on stderr/stdin (no Huh forms
yet); Ctrl-C at a prompt cancels the run. `reconcile` asks about each
conflict field, then asks once to apply the whole proposal.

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
an album's tracks in two directories, each gets a finding. Its MP3 outputs keep their ownership rows (see
step 5).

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

### Step 4 (MusicBrainz)

**Artist names** (Field registry). Decided with Kaleb: ALBUMARTIST and
ARTIST join each credited artist's own MusicBrainz name with the credit's
join phrases, as beets did by default, not the name as printed on the
release. Sort names are joined the same way. This keeps the existing
master's folders.

**Featured artists** (Metadata conventions). Decided with Kaleb: beets'
ftintitle rule, applied to the MusicBrainz artist string. When a track's
artist holds the album artist plus a part after feat., ft., featuring,
with, &, and, vs, or con, ARTIST becomes the album artist and TITLE gains
`policy.featured_in_title`, unless it already names a featured artist.
`policy.featured_artists = false` turns it off. Both are part of the
master-policy hash, so adding the key gates writers once after upgrading
until a full `reconcile`.

**Compilations** (Field registry). Decided with Kaleb: a matched album is a
compilation when its release credit is led by the Various Artists artist,
as beets' `comp` was, plus the existing exact `Various Artists` name rule.
The release group's Compilation type does not count, so single-artist
best-ofs keep their file names. Kaleb may revisit this for soundtracks.

**Search ranking and the lookup cache** (import, State). Decided with
Kaleb:

- A search asks for 25 releases by album title and album artist from the
  files' tags. Up to 10 results whose track count equals the files' are
  looked up to compare durations in disc and number order.
- Candidates rank by track-count difference, then durations (all within 3
  seconds, then not compared, then not within), then media preference,
  then country preference, then total duration difference, then
  MusicBrainz's score. The top one is proposed.
- A preference entry matches case-insensitively, each `|` alternative on
  its own: media against the first medium's format, countries against the
  release country code and its release-event area names, so `Europe`
  matches.
- The cache stores each response with its fetch time; how old a response
  may be is the reader's choice. `[musicbrainz] cache_hours = 24` for
  import, `refresh_cache_hours = 168` for refresh, neither in the policy
  hash. `--no-cache` on import and refresh refetches and replaces the
  cached entries. That refresh reuses the cache departs from the research
  notes, at Kaleb's request, so a library-wide refresh can be rerun
  without refetching everything.

**Track mapping** (import). Decided: a file maps by its release-track ID
when the release has it; else by its recording ID when exactly one free
release track has that recording; else by disc and track position when
both the file's and the track's lengths are known and within 3 seconds.
A file's disc comes from its disc directory, DISCNUMBER, a filename hint,
or 1. Each release track takes one file. Release tracks no file maps to
are listed as missing; they do not stop an unattended import, which needs
every file mapped.

**Unmapped files** (import). Decided: the review asks about each
unmapped file before the action menu: map it to a free release track,
import it as a local track, or skip it, defaulting to local. A skipped
file is not copied, or in place is left uncatalogued.

**Filename hints** (import). Decided: a file lacking TITLE or TRACKNUMBER
gets the missing ones, and a disc when it has none, from `NN. Title`,
`NN - Title`, or `D-NN Title`. They are used for mapping. On a local
track (an as-is album, or an unmatched track of a matched one) they
become pins in the proposal, shown "from filename", and are committed
only by the import. Edit can unpin them.

**In-place matching** (In-place import). Decided: an in-place import uses
`--release` or the tagged release ID and otherwise proposes the album
as-is without searching; Different match searches. `--release` needs
exactly one PATH holding exactly one album, or it is a usage error.

**File → MB review** (In-place import). Decided: the fields offered are
the editable ones except genre and lyrics, which come from the files
anyway. Album fields compare the most common file value; track fields are
compared for mapped tracks. An absent file value counts as a difference.
The questions come before the action menu, and the proposal is printed
again after them, so the approval covers what was shown. Conflicting
tagged release IDs list each release as a candidate and propose as-is.

**Already in the library** (import). Decided: a proposal whose release is
already catalogued is blocked with "already in library as DIR", whether
the source is a copy or in place. The review still offers Different
match, As-is, and Skip; a blocked album that is skipped counts as blocked
(exit 1).

**Copying import** (import). Decided:

- PATH is an album (including CD1/CD2 discs) or holds album directories
  one level down; audio deeper than that is reported, not imported.
- The recorded source is the resolved absolute album directory.
- The destination album directory must not exist or must be empty. An
  empty one is removed and replaced by the publishing rename, which uses
  the no-replace rename where available and otherwise a plain directory
  rename, which never replaces a file or a non-empty directory.
- After approval every source file is reread (stat, tags, art, audio
  identity) and the destination is checked again before staging and
  again before the rename. ReplayGain is measured on the staged copies.
- Ctrl-C before the rename discards staging and imports nothing.

**In-place recheck** (In-place import). Decided: after approval every file
is reread and the destinations checked before anything is measured or
committed, so an album changed during review is refused with nothing
recorded. The roll-forward ordering after the commit is unchanged.

**Refresh** (refresh). Decided:

- An album is unchanged when no unpinned field of its metadata before pins
  changes and no pin newly agrees with upstream. Its old snapshot stays
  accepted even if other parts of the response changed.
- An unpin is offered only when upstream newly matches the pin, so
  declining it is not asked again on every refresh.
- The track list is each track's medium, position, and release-track ID.
  A changed list, or a lookup answering with another release ID (a merge),
  is "release changed; needs rematch". `status` reports it from the newest
  cached response, without fetching.
- `status` counts pins whose value equals the accepted upstream value.

**Matched metadata** (Field registry). Decided: `discs` for a matched album
is the release's medium count, or the highest disc number if larger. A
track whose release track the snapshot lacks is built from its import
tags.

**Schema** (State). Decided: `releases` holds each matched album's accepted
release JSON with fetch and acceptance times; `import_sources` the source
of each copying import; `tracks.mb_releasetrackid` the release track each
track maps to (empty for a local track), with the recording ID taken from
the snapshot; and `mb_cache` the raw responses with their fetch time. All
but the cache go with their album when it is forgotten.

### Step 5 (export)

**Encode duration tolerance** (File safety, Test matrix). The trial on
generated fixtures (16- and 24-bit, 44.1 and 48 kHz, lengths of one
sample, around MP3 frame boundaries, and several seconds) found that
`lame --decode` returns exactly the source's sample count, because it
trims the encoder delay and padding recorded in the LAME header.
Decided with Kaleb: the encode check requires the exact count. **Still
open:** the spec also asks for real CD rips, which needs access to the
real library or approved material; until then the tolerance rests on
generated audio only.

**MP3 tags** (Field registry). The fidelity trial found every registry
tag, including multi-valued MusicBrainz IDs, multi-line lyrics, totals,
and ReplayGain, survives TagLib's ID3v2.4 writer and reads back exactly.
TagLib also writes an ID3v1 copy; the frame hash excludes it. An output's
only picture is the front cover.

**Claimed paths** (File safety, export). Decided with Kaleb: when a live
track or album has no output of its own and its desired path holds a
forgotten item's output, the row moves to it before anything else, so it
is retagged, moved, or kept rather than pruned and encoded again. When the
live item already owns another output, the album is blocked naming the
path, and the forgotten output is neither pruned nor taken over.

**Forgotten outputs in a destination directory** (File safety). Decided
with Kaleb: they do not block an album moving into the directory when the
same run may prune them (interactive approval or `--apply --prune`);
prunes run before albums. Under `--apply` without `--prune`, they block
it. A directory the album already lives in is not checked, as for the
master.

**Master cover changed outside Turnip** (export, Art). Decided with
Kaleb: export uses only catalog state, so an album whose master cover is
missing or no longer has the recorded content is skipped with "run turnip
reconcile", which adopts it. The check rehashes the cover only when its
stat changed, even when the outputs are otherwise current.

**Missing helpers** (Gates). Export plans first, then skips with a reason
(exit 1) only the albums whose work needs a missing helper: `flac` and
`lame` for encodes, `rsgain` for measuring. Retags, moves, and prunes need
none. A missing helper's version is left out of the encode-key comparison,
since that encode could not run anyway.

**Operation choice** (export). A changed output whose MPEG frames still
hash as recorded, and whose encode key is current, is retagged; otherwise
it is encoded again. Both are
reported as modified outside Turnip. An output that needs new content and
a new path is replaced in place, then moved, as master files are. New
outputs are published after the moves, so one never waits on a path
another is leaving.

**Pending outputs** (Interruption). Every content write marks its row
pending, with the hash it will publish, just before the rename, and
applied after. A rerun that finds the expected content records it; one
that finds the old content redoes the write. The row also keeps the hash
of the owned content being replaced, empty for a new output, so a
different file at a new output's path, which Turnip never wrote, blocks
the album instead of being replaced. A pending row of a forgotten item
whose file is not Turnip's, checked when planning and again right before
deleting, is dropped and the file left, unowned.

**Output ReplayGain** (export, Analysis). Stored per track and profile
with an album key naming the album's tracks and their encode keys. It is
measured when a track has no measurement with the current settings and
album key, or any track is encoded in the run. Encodes are staged first,
then measured together with the album's existing outputs, then the
results commit before any output is written.

**Cover output** (Art). `cover.jpg` is the master cover through the
embedded-art transform at the profile's `art_max` and `[art]
jpeg_quality`. Its art key is the master cover's hash and those settings;
the image is only computed when that key changes or the image is needed
for writing. `status --art` lists albums without master art, which also
have none in exports.

**Formats** (encode stages). Each track's sample rate, depth, and
channels are cached in the catalog when imported, and probed and cached
by export for tracks catalogued earlier, even in preview. Export also
checks that the decoded audio's MD5 equals the catalog's audio identity
before encoding.

**Status and scans** (status, doctor). `status` plans each profile from
the catalog alone, running no helper: outputs out of date (an
approximation when the cover output is out of date, and blind to helper
upgrades, which export catches), pending rows, albums the format gate
skips or that are blocked, and prunes. `doctor --scan` also walks every initialized
profile root, or the root holding PATH: files no output owns are
uncatalogued, applied outputs missing or with changed content are
reported, and a changed stat over unchanged content is refreshed. Each
scan replaces the findings of the roots it walked; a profile root the
catalog knows that fails its root check makes the scan incomplete. A PATH
inside a root's `.turnip/` is refused.

**Schema** (State). `outputs` holds one row per owned file and profile,
with its item set to NULL when the item is forgotten, `output_analysis`
the gain measured on outputs, `tracks` the cached audio format, and
`scan_findings` the root of each finding.

### Open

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

**MusicBrainz IDs on as-is albums** (import, as-is). An album imported
as-is keeps any `MUSICBRAINZ_*` tags but is not matched. Step 4 adds no
way to match a catalogued as-is album: linking it means `forget`, then an
in-place `import`, per the v1 scope.

**Case-only directory renames** (File safety). On a case-insensitive
filesystem, moving files into a directory whose name differs only in case
keeps the existing directory's case; the catalog records the desired
spelling, which resolves to the same directory. Case-sensitive filesystems
(freya's NFS share) are unaffected.

**Folded names on case-insensitive filesystems** (Path expression
environment). Each destination component is compared after case and
Unicode folding with what is already in its directory. macOS's APFS folds
much of that itself (it treats `Straße` and `Strasse` as one name), so
there the exact-path check fires first; the folded check matters on
case-sensitive filesystems such as freya's NFS share.

**Catalog backup inside the master** (State, potential follow-up). The
catalog lives only on freya's local disk, so losing it loses pins and
accepted snapshots, and the spec relies on a manual `VACUUM INTO` backup.
Making the tree authoritative instead (a catalog under
`<master>/.turnip/`, with the local database as a cache) was considered
and set aside: SQLite's locking and WAL mode are unreliable over NFS, state
that spans the master and profile trees would need commits across two
files, and two copies bring back the drift problems the single store
avoids. A smaller option for the research notes: after each writing
command that completes, snapshot the live database with `VACUUM INTO
'<master>/.turnip/catalog-backup.db'`, so the NAS backup covers it and
recovery is copying it back. The live database stays authoritative, and
the master's `.turnip/` is already skipped by every walk.

### Adopted by the spec

These step 1 decisions now appear in the spec as implemented: all eight
beets built-in replace rules appended after the ported ones; `discs` as the
highest disc number for unmatched albums, with `show` marking the
difference; `edition_suffix` including its leading space; exact,
case-sensitive `Various Artists`; `pad(year, 4)` keeping `(0000)`; the most
common non-empty value for album fields across tracks; the fixed database
path; profile defaults `encoder_args = ["-V0"]` and `art_max = 500`; and
the RE2 regex dialect.
