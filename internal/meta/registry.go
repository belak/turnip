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

func (t Type) String() string {
	switch t {
	case String:
		return "string"
	case Date:
		return "date"
	case Int:
		return "int"
	case Bool:
		return "bool"
	case MBID:
		return "mbid"
	case MBIDList:
		return "mbid list"
	case Analysis:
		return "analysis"
	case Image:
		return "image"
	default:
		return "unknown"
	}
}

// Field describes one managed metadata field. Both trees are stripped to
// the tags listed by the registry on every write.
type Field struct {
	Name     string
	Type     Type
	Editable bool
	Required bool
	// Derived fields are computed from other fields, never stored or read.
	Derived bool
	// Source says where the desired value comes from.
	Source string
	// Beets is the beets field this was ported from, if any.
	Beets string
	// Tags are the file tag names (TagLib property keys, per Picard's
	// mapping) that hold this field. Values are read from the first one
	// present. Image fields have none; they live in the picture blocks.
	Tags []string
}

// registry is the ported beets zero.keep_fields list, plus
// mb_releasetrackid.
var registry = []Field{
	{Name: "album", Type: String, Editable: true, Required: true, Source: "MB", Beets: "album", Tags: []string{"ALBUM"}},
	{Name: "albumartist", Type: String, Editable: true, Required: true, Source: "MB", Beets: "albumartist", Tags: []string{"ALBUMARTIST"}},
	{Name: "albumartist_sort", Type: String, Editable: true, Source: "MB", Beets: "albumartist_sort", Tags: []string{"ALBUMARTISTSORT"}},
	{Name: "genre", Type: String, Editable: true, Source: "import snapshot", Beets: "genre", Tags: []string{"GENRE"}},
	{Name: "date", Type: Date, Editable: true, Source: "MB release date", Beets: "date", Tags: []string{"DATE"}},
	{Name: "year", Type: Int, Derived: true, Source: "derived from date", Beets: "year"},
	{Name: "original_date", Type: Date, Editable: true, Source: "MB", Beets: "original_date", Tags: []string{"ORIGINALDATE"}},
	{Name: "compilation", Type: Bool, Editable: true, Source: "MB, or albumartist is Various Artists", Beets: "comp", Tags: []string{"COMPILATION"}},
	{Name: "discs", Type: Int, Derived: true, Source: "derived", Beets: "disctotal", Tags: []string{"DISCTOTAL", "TOTALDISCS"}},
	{Name: "mb_albumid", Type: MBID, Source: "MB", Beets: "mb_albumid", Tags: []string{"MUSICBRAINZ_ALBUMID"}},
	{Name: "mb_albumartistid", Type: MBIDList, Source: "MB", Beets: "mb_albumartistid", Tags: []string{"MUSICBRAINZ_ALBUMARTISTID"}},
	{Name: "mb_releasegroupid", Type: MBID, Source: "MB", Beets: "mb_releasegroupid", Tags: []string{"MUSICBRAINZ_RELEASEGROUPID"}},
	{Name: "cover", Type: Image, Source: "art policy", Beets: "images"},

	{Name: "title", Type: String, Editable: true, Required: true, Source: "MB", Beets: "title", Tags: []string{"TITLE"}},
	{Name: "artist", Type: String, Editable: true, Source: "MB", Beets: "artist", Tags: []string{"ARTIST"}},
	{Name: "composer", Type: String, Editable: true, Source: "MB", Beets: "composer", Tags: []string{"COMPOSER"}},
	{Name: "composer_sort", Type: String, Editable: true, Source: "MB", Beets: "composer_sort", Tags: []string{"COMPOSERSORT"}},
	{Name: "disc", Type: Int, Editable: true, Source: "MB", Beets: "disc", Tags: []string{"DISCNUMBER"}},
	{Name: "number", Type: Int, Editable: true, Required: true, Source: "MB", Beets: "track", Tags: []string{"TRACKNUMBER"}},
	{Name: "disc_tracks", Type: Int, Derived: true, Source: "derived: tracks on this track's disc", Beets: "tracktotal", Tags: []string{"TRACKTOTAL", "TOTALTRACKS"}},
	{Name: "lyrics", Type: String, Editable: true, Source: "import snapshot only", Beets: "lyrics", Tags: []string{"LYRICS", "UNSYNCEDLYRICS"}},
	{Name: "mb_trackid", Type: MBID, Source: "MB recording", Beets: "mb_trackid", Tags: []string{"MUSICBRAINZ_TRACKID"}},
	{Name: "mb_releasetrackid", Type: MBID, Source: "MB release track", Tags: []string{"MUSICBRAINZ_RELEASETRACKID"}},
	{Name: "mb_artistid", Type: MBIDList, Source: "MB", Beets: "mb_artistid", Tags: []string{"MUSICBRAINZ_ARTISTID"}},
	{Name: "rg_track_gain", Type: Analysis, Source: "measured", Beets: "rg_track_gain", Tags: []string{"REPLAYGAIN_TRACK_GAIN"}},
	{Name: "rg_track_peak", Type: Analysis, Source: "measured", Beets: "rg_track_peak", Tags: []string{"REPLAYGAIN_TRACK_PEAK"}},
	{Name: "rg_album_gain", Type: Analysis, Source: "measured", Beets: "rg_album_gain", Tags: []string{"REPLAYGAIN_ALBUM_GAIN"}},
	{Name: "rg_album_peak", Type: Analysis, Source: "measured", Beets: "rg_album_peak", Tags: []string{"REPLAYGAIN_ALBUM_PEAK"}},
}

var (
	byName   = map[string]Field{}
	keptTags = map[string]bool{}
)

func init() {
	for _, f := range registry {
		byName[f.Name] = f
		for _, tag := range f.Tags {
			keptTags[tag] = true
		}
	}
}

// Fields returns the registry in display order.
func Fields() []Field {
	return append([]Field(nil), registry...)
}

// Stored reports whether a field's values are kept per track in the
// library, as opposed to derived, measured, or the cover.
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

// Multi reports whether a field holds several values.
func (f Field) Multi() bool { return f.Type == MBIDList }

// Lookup returns the named field.
func Lookup(name string) (Field, bool) {
	f, ok := byName[name]
	return f, ok
}

// IsKeptTag reports whether a file tag belongs to a registry field. Any
// other tag is stripped on write.
func IsKeptTag(tag string) bool {
	return keptTags[tag]
}
