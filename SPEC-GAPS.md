# Spec gaps

Places where the spec
(`composable-music-tools/turnip-redesign-handoff-spec.md`) is ambiguous or
silent, with the section and what was needed. Resolved entries record the
decision until the spec itself is updated.

## Resolved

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
delete the album directory. Only absence makes an album missing: a
symlink, a file, or a path that cannot be read where its directory
belongs is an error, and the album stays in the library.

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

**Writing needs a terminal** (2, 3). Decided with Kaleb: `import`, `edit`,
`fix`, and `mirror NAME` refuse to run without a terminal (exit 2), since
section 2 says there is no unattended mode. This overrides section 3's
"Without a terminal" rule: import never runs unattended, even with a
release ID or `--local`. `-n` runs without a terminal.
Ctrl-C at a prompt or in the editor exits 1, keeping what was applied.

**Cover at import** (3, 9). Candidates are the rip's cover file (by
`cover_names`, top level only), the first embedded front cover, and the
Cover Art Archive front for the release; the largest by pixel count
wins, earlier on a tie. The rip's cover file is a candidate whatever
`[sidecars]` says. Unless it is the rip's `cover.jpg` or `cover.png` and
copied as a sidecar, it is written into the copy as `cover.<ext>`,
replacing the copy's `cover.*` files (never the source's). An in-place
import never replaces a file, so it only adds a cover to an album with no
`cover.*`.

**Interrupted copy** (3. Import). The copy is published, then recorded.
When an import finds its template path holding an exact copy of the rip,
and no album records it, it takes the copy as already published and
records it. An exact copy holds the same set of files a copy would place
(audio, sidecars, and the chosen cover): audio with the same audio
identity, every other file with the same bytes. Any other directory there
stops the album with an error listing each file that is missing, extra, or
different; nothing is written and the source is left alone.

**`--move`** (3. Import). Removes the files that were copied, then the
source directory if nothing else is left; files import did not copy (an
excluded `.m3u`) stay and are reported.

**Import exit code** (3. Import). Exit 1 when an album could not be
imported for a reason other than being skipped by choice or already
imported: an album directory that cannot be taken, a failed write, or,
under `-n` without a terminal, no release ID or a release that does not
fit.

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
that album. When the new data changes no value, the change screen still
shows the album, with a line saying the fetch time is recorded, and the
data is recorded only on `[a] apply` like any other change; `-n` records
nothing.

**Dry runs** (2. Commands). Decided: `-n` and mirror listing
take the writer lock, so nothing writes while they read, but change
nothing else. They open the database read-only and clear no staging
directory. With no database yet, they preview against an empty one in
memory; a database that needs migrations is an error until a writing
command runs. `doctor` reads the lock without creating or writing it.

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
as Linux NFS does, Turnip checks that the destination is free and then
does a plain rename. Turnip holds the writer lock, so only another program
could fill the destination in between, and that window is accepted. A
rename error is checked against the files, since NFS can report one for a
rename that happened. Only a staged replacement of turnip's own file uses
a replacing rename.

**Rename swaps and cycles** (5. Fix, 10. Mirror). Decided: every file
being renamed in an album first moves to a temporary name in its own
directory, `.turnip-move-<id><ext>` (the track's or mirror file's database
ID), then on to its new name, so swaps, cycles, chains, and case-only
renames all find the new name free. Each step is recorded as it
completes, so the library never records a track at a name that holds
another track's file. After a crash, the next run finds a file at its new
or temporary name by its audio identity (mirror: its recorded hash) and
finishes the move. A master file at a track's temporary name with other
audio is reported and left alone. In a mirror, writes happen between the
two passes, so a new file can take a moved file's old path.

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

**One album per release** (1. Model, 3. Import). The spec does not say
whether two albums may use one release. Decided with Kaleb: no. The
release cache is shared, so refreshing one album would move the other's
MusicBrainz baseline, turning its values into overrides it never chose.
Import reports a release another album uses as an error naming that
album, offering `[d]`, `[l]`, and `[s]`, so a second rip of a release
imports local. `edit` refuses a document that moves an album onto one,
and `albums.release_id` is UNIQUE.

## Open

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
