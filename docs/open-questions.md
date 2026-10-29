# Open questions

Decisions the redesign left for Kaleb, in rough order of how soon they
matter. Each has a fuller entry under Open in `SPEC-GAPS.md`. Nothing here
has been tried against the real library yet; every test runs on generated
files.

## Approving the whole library

After `turnip import` takes in the existing master in place, the first
`turnip fix` shows a change screen and asks for approval once per album,
about 200 times. `q` stops the run, so the only way through is answering
each one.

Options: an "apply to all remaining" key on the change screen, a flag that
applies every album whose screen has no errors, or leaving it as is and
running `fix` on a few directories at a time.

## Lyrics

The edit document leaves lyrics out, since editing multi-line values is a
non-goal. That also means import's `[e]` cannot keep a rip's lyrics, so
they are dropped on import. Lyrics already in the library are kept as
they are.

Options: keep a rip's lyrics as an override automatically at import, make
them editable as a TOML multi-line string, or accept that they are
dropped.

## Database backup

The database now holds every override, and the files carry no turnip data
to rebuild it from, so losing it loses every correction. It lives only on
freya's local disk.

The cheapest option: after each writing command, snapshot the live
database with `VACUUM INTO '<master>/.turnip/library-backup.db'`, so the
NAS backup covers it and recovery is copying it back. Every walk already
skips the master's `.turnip/`.

## Smaller items

- **Composer as a list.** The spec's edit mockup shows the MusicBrainz
  composer as an array. Turnip still joins composers with ", " into one
  value, as beets did. Changing it means making composer multi-valued in
  the field registry.
- **Encode length check.** The mirror's MP3 encode requires the decoded
  length to equal the source's exactly. That rests on generated audio
  only; confirming it needs a few real CD rips.
- **Case-only renames on macOS.** On a case-insensitive filesystem, a
  directory whose name changes only in case keeps its old case on disk.
  freya's case-sensitive NFS share is unaffected.
