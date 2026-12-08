// Package meta defines the field registry and the field values of a
// track: as MusicBrainz gives them, as read from tags, and as written.
package meta

// Type is a field's value type.
type Type uint8

// Field types.
const (
	String   Type = iota + 1
	Date          // YYYY[-MM[-DD]]
	Int           // non-negative integer
	Bool          // true or false
	MBID          // one MusicBrainz identifier
	MBIDList      // several MusicBrainz identifiers
	Analysis      // a measured ReplayGain value
	Image         // embedded front cover
)

// Field describes one managed metadata field. tag writes the fields in
// tags.fields and removes every other tag but the ReplayGain ones.
type Field struct {
	Name     string
	Type     Type
	Editable bool
	// Required fields must have a value on every track.
	Required bool
	// Album fields describe the whole album. turnip.toml writes them
	// under [album] unless the tracks disagree; the rest go per track.
	Album bool
	// PerTrack fields differ by track by their nature, so [album] in
	// turnip.toml cannot set them: the title, number, and lyrics.
	PerTrack bool
	// Zero is set for an integer field where 0 is a value rather than
	// none: the track number, 0 for a pregap track.
	Zero bool
	// Derived fields are computed from other fields, never stored or read.
	Derived bool
	// Detail fields are bookkeeping (IDs, sort names, totals) that the
	// change screen counts in one line instead of showing.
	Detail bool
	// Source says where the desired value comes from.
	Source string
	// Beets is the beets field this was ported from, if any.
	Beets string
	// Tags are the file tag names (TagLib property keys, per Picard's
	// mapping) that hold this field. Values are read from the first one
	// present, and written only to the first; the rest are spellings
	// other taggers use. Image fields have none; they live in the picture
	// blocks.
	Tags []string
}

// registry is the ported beets zero.keep_fields list, plus
// mb_releasetrackid.
var registry = []Field{
	{Name: "album", Type: String, Editable: true, Required: true, Source: "MB", Beets: "album", Tags: []string{"ALBUM"}, Album: true},
	{Name: "albumartist", Type: String, Editable: true, Required: true, Source: "MB", Beets: "albumartist", Tags: []string{"ALBUMARTIST", "ALBUM ARTIST", "ALBUM_ARTIST"}, Album: true},
	{Name: "albumartist_sort", Type: String, Editable: true, Source: "MB", Beets: "albumartist_sort", Tags: []string{"ALBUMARTISTSORT"}, Album: true, Detail: true},
	{Name: "genre", Type: String, Editable: true, Source: "turnip.toml", Beets: "genre", Tags: []string{"GENRE"}, Album: true},
	{Name: "date", Type: Date, Editable: true, Source: "MB release date", Beets: "date", Tags: []string{"DATE", "YEAR"}, Album: true},
	{Name: "year", Type: Int, Derived: true, Source: "derived from date", Beets: "year", Album: true},
	{Name: "original_date", Type: Date, Editable: true, Source: "MB", Beets: "original_date", Tags: []string{"ORIGINALDATE"}, Album: true},
	{Name: "compilation", Type: Bool, Editable: true, Source: "MB, or albumartist is Various Artists", Beets: "comp", Tags: []string{"COMPILATION"}, Album: true},
	{Name: "discs", Type: Int, Derived: true, Source: "derived", Beets: "disctotal", Tags: []string{"DISCTOTAL", "TOTALDISCS", "DISCC"}, Album: true, Detail: true},
	{Name: "mb_albumid", Type: MBID, Source: "MB", Beets: "mb_albumid", Tags: []string{"MUSICBRAINZ_ALBUMID"}, Album: true, Detail: true},
	{Name: "mb_albumartistid", Type: MBIDList, Source: "MB", Beets: "mb_albumartistid", Tags: []string{"MUSICBRAINZ_ALBUMARTISTID"}, Album: true, Detail: true},
	{Name: "mb_releasegroupid", Type: MBID, Source: "MB", Beets: "mb_releasegroupid", Tags: []string{"MUSICBRAINZ_RELEASEGROUPID"}, Album: true, Detail: true},
	{Name: "cover", Type: Image, Source: "art policy", Beets: "images", Album: true},

	{Name: "title", Type: String, Editable: true, Required: true, PerTrack: true, Source: "MB", Beets: "title", Tags: []string{"TITLE"}},
	{Name: "artist", Type: String, Editable: true, Source: "MB", Beets: "artist", Tags: []string{"ARTIST"}},
	{Name: "composer", Type: String, Editable: true, Source: "MB", Beets: "composer", Tags: []string{"COMPOSER"}},
	{Name: "composer_sort", Type: String, Editable: true, Source: "MB", Beets: "composer_sort", Tags: []string{"COMPOSERSORT"}, Detail: true},
	{Name: "disc", Type: Int, Editable: true, Source: "MB", Beets: "disc", Tags: []string{"DISCNUMBER", "DISC"}},
	{Name: "number", Type: Int, Editable: true, PerTrack: true, Source: "MB", Beets: "track", Tags: []string{"TRACKNUMBER", "TRACK"}, Zero: true},
	{Name: "disc_tracks", Type: Int, Derived: true, Source: "derived: tracks on this track's disc", Beets: "tracktotal", Tags: []string{"TRACKTOTAL", "TOTALTRACKS", "TRACKC"}, Detail: true},
	{Name: "lyrics", Type: String, Editable: true, PerTrack: true, Source: "turnip.toml", Beets: "lyrics", Tags: []string{"LYRICS", "UNSYNCEDLYRICS"}},
	{Name: "comment", Type: String, Editable: true, Source: "turnip.toml", Beets: "comments", Tags: []string{"COMMENT", "DESCRIPTION"}},
	{Name: "mb_trackid", Type: MBID, Source: "MB recording", Beets: "mb_trackid", Tags: []string{"MUSICBRAINZ_TRACKID"}, Detail: true},
	{Name: "mb_releasetrackid", Type: MBID, Source: "MB release track", Tags: []string{"MUSICBRAINZ_RELEASETRACKID"}, Detail: true},
	{Name: "mb_artistid", Type: MBIDList, Source: "MB", Beets: "mb_artistid", Tags: []string{"MUSICBRAINZ_ARTISTID"}, Detail: true},
	{Name: "rg_track_gain", Type: Analysis, Source: "measured", Beets: "rg_track_gain", Tags: []string{"REPLAYGAIN_TRACK_GAIN"}},
	{Name: "rg_track_peak", Type: Analysis, Source: "measured", Beets: "rg_track_peak", Tags: []string{"REPLAYGAIN_TRACK_PEAK"}},
	{Name: "rg_album_gain", Type: Analysis, Source: "measured", Beets: "rg_album_gain", Tags: []string{"REPLAYGAIN_ALBUM_GAIN"}},
	{Name: "rg_album_peak", Type: Analysis, Source: "measured", Beets: "rg_album_peak", Tags: []string{"REPLAYGAIN_ALBUM_PEAK"}},
}

var byName, byTag = index()

// index maps each field by name and by each of its file tags.
func index() (byName, byTag map[string]Field) {
	byName, byTag = map[string]Field{}, map[string]Field{}
	for _, f := range registry {
		byName[f.Name] = f
		for _, tag := range f.Tags {
			byTag[tag] = f
		}
	}
	return byName, byTag
}

// ForTag returns the field a file tag belongs to.
func ForTag(tag string) (Field, bool) {
	f, ok := byTag[tag]
	return f, ok
}

// Fields returns the registry in display order.
func Fields() []Field {
	return append([]Field(nil), registry...)
}

// Stored reports whether a field's values are read from the tags, as
// opposed to derived, measured, or the cover.
func (f Field) Stored() bool {
	return !f.Derived && f.Type != Analysis && f.Type != Image
}

// StoredFields lists the stored fields in display order.
func StoredFields() []Field {
	var out []Field
	for _, f := range registry {
		if f.Stored() {
			out = append(out, f)
		}
	}
	return out
}

// Writable reports whether tag writes the field: it has a file tag and is
// not a ReplayGain value, which gain owns.
func (f Field) Writable() bool { return len(f.Tags) > 0 && f.Type != Analysis }

// TagFields returns the names of the writable fields in registry order,
// the default of tags.fields.
func TagFields() []string {
	var out []string
	for _, f := range registry {
		if f.Writable() {
			out = append(out, f.Name)
		}
	}
	return out
}

// Multi reports whether a field holds several values.
func (f Field) Multi() bool { return f.Type == MBIDList }

// Lookup returns the named field.
func Lookup(name string) (Field, bool) {
	f, ok := byName[name]
	return f, ok
}
