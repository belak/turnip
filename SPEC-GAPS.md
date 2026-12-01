# Spec gaps

Places where a spec is ambiguous or silent, with the section and what was
needed. Resolved entries record the decision until the spec itself is
updated.

## v2: open

Gaps in the v2 spec (`docs/handoff/turnip-v2-spec.md`), which replaces the
redesign spec below. Each entry records the choice made so the build could
continue; none is settled with Kaleb yet. Settled ones move to the next
section.

**Commented lines** (3.1). The example ends the `[album]` commented lines
with `# MB` but the track lines with nothing. A commented line has no note
when the release has a value, and `# MB: (none)` when it has none. An
override's note is `# MB: <value>`, `(none)`, or `(varies)` for an
`[album]` override of a field that differs between tracks.

**Seeding placement** (3.2, 3.6). 3.2 says `tag --local` puts "a field equal
on every track under `[album]`"; 3.6 says seeding puts each field at its
registry level. Followed 3.6: album-level fields go under `[album]` when
every track agrees and under each track otherwise, and track-level fields
(such as `artist`) always go under each track.

**Wrong-type dates** (3.5). A date must be `"YYYY"`, `"YYYY-MM"`, or
`"YYYY-MM-DD"` (a TOML date or a bare year also work).

**Local header** (3.2). The spec shows no header comment on a local
album's file. Turnip writes a three-line header like the released one,
saying that every value is written and a deleted line clears its tag.

**Staging for retags** (2.1). "Staged and verified as today" stages under
the root, which `tag` does not need. Each file is copied into a
`.turnip-tmp-<random>` directory inside the album directory (same
filesystem), written, verified with `flac -t`, its audio identity, and a
read-back, then renamed over the original. `inspect` skips such entries,
and the next write in the album removes any a crash left. `turnip.toml` is
written the same way.

**When a refresh rewrites `turnip.toml`** (2.1, 3.3). A refresh (asked for,
or a cache miss for an album that names its release) rewrites the file only
when an existing commented line would change. Commented lines the user
deleted do not count, so a sparse file stays sparse and an unchanged
release reports "up to date".

**Seeding a new local track is a rewrite** (3.2, 3.3). 3.3's list of
rewrite events omits it, but a local album's file holds every value, so the
new track's table is written. Seeded values equal to `[album]` are left
out of the track table.

**What a backup guards** (3.3). "A rewrite that changes more than the
commented lines" is read as: anything besides turnip's header, the
commented base lines, the `# MB:` notes, and the file names after table
headings differs, including the user's own comments.

**Caching without a write** (2.1). "The new release is cached only on
approval." When a fetched release changes nothing in the album there is
nothing to approve; it is cached anyway, except under `-n`, so the next
run does not fetch again.

**Two files claiming one release track** (2.1). This is an error naming
both, as the spec says, even when the matcher could place the second file
by its number.

**The release prompt** (2.1). "Search again (prefilled)" on a line-based
terminal asks for the album and the artist in turn, showing the current
value in brackets; an empty answer keeps it. Candidates with the album's
track count are looked up in full (one request a second) to check
durations; the others show their track count instead.

**Editing `mb_release` inside `e`** (2.1). The saved text is planned as a
rematch from the release the edited text was proposed for, so overrides
are re-evaluated exactly as with `--release`.

**Quitting and terminals** (2.1, 5). `q` exits 0 with nothing written.
Without a terminal and without `-n`, a plan with changes exits 1 ("needs a
terminal").

**`disc_tracks` without a number** (3.4). The derived `TRACKTOTAL` is
written only for tracks with a number, so a non-album bucket's files carry
none.

**Aside names keep `.flac`** (2.4). A file moved aside to break a cycle is
named `.turnip-swap-<hash>.flac`, not `.turnip-swap-<hash>`, so the next run
reads it as one of the album's tracks, plans its final name from its tags,
and checks that name's hash.

**Rename order** (2.4). Files are renamed inside the album directory
first, then the directory moves. Of two names for one file, the one
already at its target is kept, else the first in name order. Directories
emptied by the move are removed only under the root, nearest first.

**The ReplayGain family** (1, 2.3). `gain` owns every `REPLAYGAIN_*` tag,
so it writes exactly the four (or, in track mode, two) it computes and
removes others such as `REPLAYGAIN_REFERENCE_LOUDNESS`. In track mode the
files missing from the cache are measured in one rsgain run without
`--album`, which reports each file on its own. An album rsgain finds
entirely silent is an error.

**Choosing a cover** (2.2). Ties on pixel count go to the first of: the
cover file (only on `--refresh`), the `art.cover_names` images, the files'
embedded fronts, the Cover Art Archive's. A refresh whose new cover has
the other format writes it and removes the old file, so there is still one
cover file. With no image anywhere, `art` changes nothing. In track mode a
file with no front cover loses its other pictures. When the Cover Art
Archive cannot be reached, `art` warns and chooses from the local images.

**The Cover Art Archive cache** (7). The listing is cached and used until
`--refresh`; images are cached by ID and never fetched twice. The fetch is
read-only for the album, so it is cached at once rather than on approval.

**Warnings with nothing to do** (3.5). A plan with no changes prints "up to
date" and no screen, so its warnings (such as a `cover.jpg` that
`art = "track"` ignores) are not shown.

**`fix` flags** (2, 4). `fix --refresh` refetches the release, as `tag
--refresh` does; it does not redo the cover choice, which only `art
--refresh` does. `fix` has no `--keep`, as in the spec's usage line; run
`tag --keep` first. The cover file is written after the ReplayGain
measurement and before the per-file writes.

**Import details** (4). `import` takes `--keep`, which the rules mention
though the usage line does not. The "already imported" check runs before
the review: when the target exists and holds the source's audio, `import`
runs `fix` there (with its own screen) and then `--move`; a target holding
other audio is an error naming both. When the copy plans differently, the
copy's plan is shown and, once approved, applied without copying again.
Each copied file is checked by content hash, and each audio file also by
`flac -t` and its audio identity. `-n` removes a leftover staging
directory too, since that is not a change to the album.

**Qualified keys and renames** (2.4, 3.0). A key qualified by a file name
breaks when the file is renamed, yet 2.4 says `rename` never touches
`turnip.toml` and cannot orphan an entry. Inside `fix` and `import`,
`tag` plans with the names `rename` will give, so the table comments name
the new files and a qualified key follows its file (a rewrite). A
standalone `rename` of files that share audio still leaves their qualified
keys behind; the next `tag` reports the entries as matching no file.

**Pregap tracks** (2.1, 3.1, 6). A release can have a track 0, which
MusicBrainz lists as the medium's `pregap` (mmhmm,
`0643e593-4e93-4dd3-a048-6b297da73a67`). Turnip maps it like any track, so a
rip may hold the hidden track as its own file or leave it out. Track number
0 is a value (`number = 0` in `turnip.toml`, `TRACKNUMBER=0`); 0 on any
other number field is still an error. The default template tests the new
`has_number` instead of `number > 0`, so the track is `00. Title.flac`.
`TRACKTOTAL` does not count it, matching MusicBrainz's track count, and the
release prompt also looks up candidates with one track fewer than the rip,
since a search result's count leaves the pregap out.

## v2: decided with Kaleb

**Release IDs only, no URLs** (2.1, 3.1). Against 2.1: `mb_release`,
`--release`, and the release prompt all take a bare release ID, and a URL
is an error ("is not a MusicBrainz release ID").

**Clearing** (3.1). A field holds a list of values, so `[]` clears any
field, and generated files write `[]` for "no value". A single value must
be a real one: `""`, `false`, and `0` are errors that say to use `[]`. The
spec also lets `""` clear; `0` could not, since a pregap track is number 0.

**`paths.root` has no default** (2.4, 6). Section 6 lists `root =
"~/music"` among values that all have defaults, but the root must be set
somewhere: `--root`, `TURNIP_ROOT`, or `paths.root`. `rename`,
`fix`, and `import` error without one.

**Which fields `tags.fields` may list** (1, 6). Any registry field with a
file tag except the `rg_*` values: the default is all of them, including the
derived `discs` and `disc_tracks` and the `mb_*` IDs. `year` and `cover` have
no tag of their own and cannot be listed. On a released album the IDs
matching uses are written whatever the list says: section 1's two mapping
IDs, plus `mb_trackid` (the recording), which a rematch maps by.

## Redesign spec

Gaps in `composable-music-tools/turnip-redesign-handoff-spec.md`, which
turnip v1 implements.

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

**Refresh** (8. Cache). `--refresh` skips a release whose cache entry was
fetched within `refresh_after`; `--refresh=all` refetches every selected
one. The new data is matched to the album's tracks the way an edit's
rematch is, so a release whose track list no longer fits is an error for
that album. When the new data changes no value, it is recorded at once,
since nothing is written to files, so a long refresh resumes where it
stopped; `-n` records nothing.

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
`REPLAYGAIN_REFERENCE_LOUDNESS`. Decided: `fix` removes them, since only
each field's canonical tag is written.

**Lyrics tag** (Field registry). 34 master tracks hold lyrics only in
`UNSYNCEDLYRICS`, which mediafile also writes. Decided: `lyrics` reads
`LYRICS`, then `UNSYNCEDLYRICS`; writes use `LYRICS`. Synced lyrics (ID3
`SYLT`, LRC) are out of scope.

**COMPILATION false** (Field registry). beets wrote `COMPILATION=0` on every
track. Decided: write `COMPILATION=1` only when true and omit it otherwise,
per Picard, so `fix` strips the zeros.

**Artist names** (Field registry). Decided with Kaleb: ALBUMARTIST and
ARTIST join each credited artist's own MusicBrainz name with the credit's
join phrases, as beets did by default, not the name as printed on the
release. Sort names are joined the same way. This keeps the existing
master's folders.

**Compilations** (Field registry). Decided with Kaleb: a matched album is a
compilation when its release credit is led by the Various Artists artist,
as beets' `comp` was, plus the existing exact `Various Artists` name rule.
The release group's Compilation type does not count, so single-artist
best-ofs keep their file names. Kaleb may revisit this for soundtracks.

**Matched metadata** (Field registry). `discs` for a matched album is
the release's medium count, or the highest disc number if larger.

**Filename hints** (3. Import). A file lacking TITLE or TRACKNUMBER gets
the missing ones, and a disc when it has none, from `NN. Title`,
`NN - Title`, or `D-NN Title`, for mapping to a release only. They are
never written.

**No-clobber publication** (File safety). Decided: moves, copies, and new cover files publish with a no-replace rename (`renameat2(RENAME_NOREPLACE)` on
Linux, `renamex_np(RENAME_EXCL)` on macOS). Where the filesystem lacks it,
as Linux NFS does, Turnip creates a hard link, which fails atomically if
the destination exists, then removes the old name; a crash between the two
leaves two names on one file, and the next run removes the old one. Only a
staged replacement of turnip's own file uses a replacing rename.

**Staging behind symlinks** (File safety). Decided: staging is
opened component by component with `O_NOFOLLOW`, and cleared with
descriptor-relative deletes, so a symlink at `.turnip`, `staging`, or
inside it is refused instead of followed.

**Silent albums** (Metadata conventions, ReplayGain). rsgain 3.8 reports a
silent track as 0.00 dB with peak 0, and an entirely silent album's gain
as `inf`. Decided with Kaleb: an entirely silent album is almost certainly
a bad rip, so measuring it fails with that reason and the album is not
written. A silent track in an audible album keeps rsgain's
0 dB.

**Analysis settings key** (State). Decided: a fixed string naming rsgain,
ReplayGain 2, -18 LUFS, sample peak, and album mode. It does not include
the rsgain version, so upgrading rsgain does not re-measure the library.

**MP3 tags** (Field registry). The fidelity trial found every registry
tag, including multi-valued MusicBrainz IDs, multi-line lyrics, totals,
and ReplayGain, survives TagLib's ID3v2.4 writer and reads back exactly.
TagLib also writes an ID3v1 copy; the frame hash excludes it. A mirror MP3's
only picture is the front cover.

**Formats** (10. Mirror). Each track's sample rate, depth, and channels
are recorded at import, and again when `fix` sees new audio; the MP3
encoder's format gate reads them from the library. The decoded audio's
MD5 must equal the track's audio identity before encoding.

**Folded names on case-insensitive filesystems** (Path expression
environment). Each destination component is compared after case and
Unicode folding with what is already in its directory. macOS's APFS folds
much of that itself (it treats `Straße` and `Strasse` as one name), so
there the exact-path check fires first; the folded check matters on
case-sensitive filesystems such as freya's NFS share.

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

**Encode duration tolerance** (File safety, Test matrix). The trial on
generated fixtures (16- and 24-bit, 44.1 and 48 kHz, lengths of one
sample, around MP3 frame boundaries, and several seconds) found that
`lame --decode` returns exactly the source's sample count, because it
trims the encoder delay and padding recorded in the LAME header.
Decided with Kaleb: the encode check requires the exact count. **Still
open:** the spec also asks for real CD rips, which needs access to the
real library or approved material; until then the tolerance rests on
generated audio only.

**Case-only directory renames** (File safety). On a case-insensitive
filesystem, moving files into a directory whose name differs only in case
keeps the existing directory's case; the library records the desired
spelling, which resolves to the same directory. Case-sensitive filesystems
(freya's NFS share) are unaffected.

**Database backup** (1. Model). The database lives only on freya's local
disk, and it now holds every override, so losing it loses them; the
files carry no turnip data to rebuild from. Making the tree
authoritative was set aside: SQLite's locking and WAL mode are unreliable
over NFS. A smaller option: after each writing command, snapshot the live
database with `VACUUM INTO '<master>/.turnip/library-backup.db'`, so the
NAS backup covers it and recovery is copying it back. The master's
`.turnip/` is already skipped by every walk.
