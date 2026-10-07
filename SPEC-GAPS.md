# Spec gaps

Places where the implementation spec was ambiguous or silent, with the
section and what was needed. Resolved entries record the decision until the
spec itself is updated.

## Resolved

**Artist alias matching** (Configuration, `[[paths.artist_aliases]]`). The
spec says aliases match "the whole albumartist, like beets' rewrite", but
beets' rewrite uses `re.match`, which is anchored only at the start. Decided:
match the whole value, case-insensitively. This differs from beets for the
three ported rules without a trailing `.*` (Spirit of Kansas City, Oxblood
Melodians, Stout featuring Hilary Alexander): a longer name starting with
them is no longer aliased.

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

**Leaked artist aliases** (Field registry trial). beets' rewrite leaked
into the tags: all 22 albums in alias folders have `ALBUMARTIST` and
`ARTIST` equal to the folder name, including *The Oxblood Melodians*
(2020) tagged "Jonathan Doyle". Decided: tags carry the real MusicBrainz
credits; only paths use the leader. Adoption should therefore offer to
revert these, not pin them.

## Open

**Pin defaults for leaked aliases** (import --adopt). Adoption proposes a
pin, default yes, for every editable field where the file differs from
policy over the fetched release. For the leaked names above, default yes
keeps the leak. Step 4 needs a rule, for example default No when the file
value is an alias folder and the MB value matches that alias's pattern.
Related: if the leader should show in a player's album-artist view for a
given album, a pin on `albumartist` does that, and then `path_artist`
follows the pin. Whether `artist_aliases` is still needed once pins
exist (it also drives `path_track_artist` in compilations) is a question
for the research notes.

**Master root is not a mount point** (Roots). The NFS mount on freya is
`/mnt/amarant/media`; the master `/mnt/amarant/media/Music Lossless` is a
directory inside it. `doctor --init-root` will refuse it without
`--not-a-mount`.

**`show` input before the catalog exists** (Commands, Build order step 1).
Step 1 `show` takes directories (`turnip show PATH...`) because there is no
catalog to query. The spec's `show` takes a QUERY. Step 2 needs to decide
whether directory mode survives next to QUERY, and how the two are told
apart.

**Built-in replace rules after the ported ones** (Configuration mapping
table). The spec appends all eight beets built-ins after the eleven ported
rules. beets merged them as a dict, so the five built-ins whose patterns
the user config already had were not applied a second time; only
`[<>:"\?\*\|]`, `^\s+`, and `^-` followed. Implemented per the spec. The
results differ only for a component ending in a dot followed by
whitespace: beets left `foo.`, Turnip gives `foo_`.

**Deriving `discs` for unmatched albums** (Field registry). The registry
says `discs` is derived but not from what when there is no MusicBrainz
release. Implemented as the highest disc number among the album's tracks.
beets used the `DISCTOTAL` tag, so an album tagged `DISCTOTAL=2` with only
disc 1 present would lose its `1.` prefix. `show` marks such albums.

**Edition suffix spacing** (Path expression environment). The spec calls
`edition_suffix` "a bracketed disambiguator" without saying whether it
includes the separating space. Implemented as including it (`" [2014]"`),
which is what beets' `aunique` produces and what the default expression
`... + ")" + edition_suffix` needs.

**`Various Artists` test** (Path expression environment, `compilation`).
The spec says albumartist "is `Various Artists`"; implemented as exact,
case-sensitive equality. beets' path rule `albumartist:Various Artists` was
a case-insensitive substring query (and parsed as two terms), so it matched
more albums.

**Year in the album component** (Configuration). The spec's example uses
`string(year)`; beets' `$year` is zero-padded to four digits, so an undated
album rendered `(0000)`. The default config uses `pad(year, 4)` to keep
existing paths.

**Album fields across tracks** (import, as-is). When an unmatched album's
files disagree on an album-scoped field, the spec does not say which value
is desired. Implemented as the most common non-empty value; `show` marks
the field and lists each value with its count.

**Database location** (State). The spec gives
`$XDG_DATA_HOME/turnip/turnip.db` as an example but no config key or flag.
Implemented as that fixed path for now.

**Profile defaults** (Configuration). Implemented `encoder_args = ["-V0"]`
and `art_max = 500` as defaults for any profile that omits them, from the
ported beets `alternatives` and `convert` settings.

**Regex dialect** (Configuration). Ported patterns are Go RE2. `\s` in Go
matches ASCII whitespace only, where beets' Python patterns matched Unicode
whitespace too, so a no-break space next to a colon is not collapsed. The
curly-quote rules are written `\x{2018}` instead of Python's `\u2018`.

**Cover selection** (Metadata conventions, Art). "Chosen by `cover_names`
order" does not say whether a name must equal the file's stem or only
appear in it; beets' fetchart matched substrings. Step 1 only reports the
images it finds, so this is needed by step 2.
