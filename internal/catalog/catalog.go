// Package catalog loads catalogued albums from the database and computes
// their desired state: house policy over the import snapshot, with pins
// replacing values, plus stored analysis, rendered into paths and tags.
package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rsgain"
)

// MasterExt is the extension of every master file.
const MasterExt = ".flac"

// Asset kinds.
const (
	Cover   = "cover"
	Sidecar = "sidecar"
	Paired  = "paired"
)

// Album is one catalogued album and everything recorded about it.
type Album struct {
	Row     dbq.Album
	Tracks  []*Track
	Assets  []dbq.Asset
	Pins    []dbq.Pin
	Edition string
	// Release is the accepted MusicBrainz snapshot of a matched album, and
	// ReleaseRow its stored row; both nil for an as-is album.
	Release    *mb.Release
	ReleaseRow *dbq.Release
	// Source is the source directory of a copying import, if any.
	Source string
	// PendingCover is a cover an import will create, for planning an album
	// that is not catalogued yet.
	PendingCover *PendingCover
}

// PendingCover is a cover file that does not exist yet.
type PendingCover struct {
	// Path is where it will be written, root-relative.
	Path string
	Data []byte
}

// Track is one catalogued track.
type Track struct {
	Row      dbq.Track
	Import   meta.TrackTags
	Analysis *dbq.Analysis
}

// Dir returns the album's current directory: the directory holding its
// tracks' recorded paths, or for CD1/CD2-style rips their parent.
func (a *Album) Dir() string {
	return commonDir(a.TrackPaths())
}

// TrackPaths returns each track's recorded path.
func (a *Album) TrackPaths() []string {
	out := make([]string, len(a.Tracks))
	for i, t := range a.Tracks {
		out[i] = t.Row.Path
	}
	return out
}

// Cover returns the album's cover asset, if it has one.
func (a *Album) Cover() *dbq.Asset {
	for i := range a.Assets {
		if a.Assets[i].Kind == Cover {
			return &a.Assets[i]
		}
	}
	return nil
}

func commonDir(files []string) string {
	if len(files) == 0 {
		return ""
	}
	dir := filepath.Dir(files[0])
	for _, f := range files[1:] {
		for !within(filepath.Dir(f), dir) {
			dir = filepath.Dir(dir)
		}
	}
	return dir
}

func within(path, dir string) bool {
	return dir == "." || path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// Load reads every catalogued album.
func Load(ctx context.Context, q *dbq.Queries) ([]*Album, error) {
	albums, err := q.ListAlbums(ctx)
	if err != nil {
		return nil, fmt.Errorf("list albums: %w", err)
	}
	tracks, err := q.ListTracks(ctx)
	if err != nil {
		return nil, fmt.Errorf("list tracks: %w", err)
	}
	assets, err := q.ListAssets(ctx)
	if err != nil {
		return nil, fmt.Errorf("list assets: %w", err)
	}
	imports, err := q.ListImportTags(ctx)
	if err != nil {
		return nil, fmt.Errorf("list import tags: %w", err)
	}
	pins, err := q.ListPins(ctx)
	if err != nil {
		return nil, fmt.Errorf("list pins: %w", err)
	}
	analysis, err := q.ListAnalysis(ctx)
	if err != nil {
		return nil, fmt.Errorf("list analysis: %w", err)
	}
	suffixes, err := q.ListEditionSuffixes(ctx)
	if err != nil {
		return nil, fmt.Errorf("list edition suffixes: %w", err)
	}
	out, err := assemble(albums, tracks, assets, imports, pins, analysis, suffixes)
	if err != nil {
		return nil, err
	}
	releases, err := q.ListReleases(ctx)
	if err != nil {
		return nil, fmt.Errorf("list releases: %w", err)
	}
	sources, err := q.ListImportSources(ctx)
	if err != nil {
		return nil, fmt.Errorf("list import sources: %w", err)
	}
	byID := map[int64]*Album{}
	for _, a := range out {
		byID[a.Row.ID] = a
	}
	for _, row := range releases {
		a := byID[row.AlbumID]
		if a == nil {
			continue
		}
		r, err := mb.Decode([]byte(row.Data))
		if err != nil {
			return nil, fmt.Errorf("album %d snapshot: %w", row.AlbumID, err)
		}
		a.Release, a.ReleaseRow = r, &row
	}
	for _, row := range sources {
		if a := byID[row.AlbumID]; a != nil {
			a.Source = row.Path
		}
	}
	return out, nil
}

// LoadAlbum reads one album by ID.
func LoadAlbum(ctx context.Context, q *dbq.Queries, id int64) (*Album, error) {
	all, err := Load(ctx, q)
	if err != nil {
		return nil, err
	}
	for _, a := range all {
		if a.Row.ID == id {
			return a, nil
		}
	}
	return nil, fmt.Errorf("album %d: %w", id, sql.ErrNoRows)
}

func assemble(albums []dbq.Album, tracks []dbq.Track, assets []dbq.Asset, imports []dbq.ImportTag,
	pins []dbq.Pin, analysis []dbq.Analysis, suffixes []dbq.EditionSuffix,
) ([]*Album, error) {
	byID := map[int64]*Album{}
	out := make([]*Album, 0, len(albums))
	for _, row := range albums {
		a := &Album{Row: row}
		byID[row.ID] = a
		out = append(out, a)
	}
	trackByID := map[int64]*Track{}
	for _, row := range tracks {
		a := byID[row.AlbumID]
		if a == nil {
			continue
		}
		t := &Track{Row: row, Import: meta.TrackTags{Tags: map[string][]string{}}}
		trackByID[row.ID] = t
		a.Tracks = append(a.Tracks, t)
	}
	for _, row := range assets {
		if a := byID[row.AlbumID]; a != nil {
			a.Assets = append(a.Assets, row)
		}
	}
	for _, row := range imports {
		t := trackByID[row.TrackID]
		if t == nil {
			continue
		}
		tags, err := DecodeTags(row.Tags)
		if err != nil {
			return nil, fmt.Errorf("track %d import tags: %w", row.TrackID, err)
		}
		t.Import = meta.TrackTags{Tags: tags, Disc: int(row.DirDisc)}
	}
	for _, row := range pins {
		if a := byID[row.AlbumID]; a != nil {
			a.Pins = append(a.Pins, row)
		}
	}
	for _, row := range analysis {
		if t := trackByID[row.TrackID]; t != nil {
			t.Analysis = &row
		}
	}
	for _, row := range suffixes {
		if a := byID[row.AlbumID]; a != nil {
			a.Edition = row.Suffix
		}
	}
	return out, nil
}

// EncodeTags stores a tag map as JSON.
func EncodeTags(tags map[string][]string) string {
	if tags == nil {
		tags = map[string][]string{}
	}
	data, err := json.Marshal(tags)
	if err != nil {
		panic(err) // a map of strings always marshals
	}
	return string(data)
}

// DecodeTags reads a tag map stored by EncodeTags.
func DecodeTags(s string) (map[string][]string, error) {
	tags := map[string][]string{}
	if err := json.Unmarshal([]byte(s), &tags); err != nil {
		return nil, err
	}
	return tags, nil
}

// Now is the timestamp format stored in the catalog.
func Now() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

// Policy is the master policy that turns catalog state into desired state.
type Policy struct {
	Renderer   *paths.Renderer
	Art        art.Policy
	ReplayGain bool
	Featured   meta.Featured
}

// Desired is an album's desired state.
type Desired struct {
	Meta *meta.Album
	// Paths are the rendered track paths, aligned with Album.Tracks.
	Paths *paths.AlbumPaths
	// Tags are each track's desired tags, aligned with Album.Tracks.
	Tags []map[string][]string
	// NeedsAnalysis is set when ReplayGain is enabled and some track has
	// no measurement with the current settings. Its gain tags are then
	// left out until it is measured.
	NeedsAnalysis bool
	// PinErrs are pins that no longer apply.
	PinErrs []error
}

// Upstream computes an album's metadata before pins: house policy over the
// accepted MusicBrainz snapshot, or over the import snapshot for an as-is
// album and for unmatched tracks.
func (p Policy) Upstream(a *Album) *meta.Album {
	snaps := make([]meta.TrackTags, len(a.Tracks))
	ids := make([]string, len(a.Tracks))
	for i, t := range a.Tracks {
		snaps[i] = t.Import
		ids[i] = t.Row.MbReleasetrackid
	}
	if a.Release != nil {
		return meta.FromRelease(a.Release, snaps, ids, p.Featured)
	}
	return meta.FromTags(snaps)
}

// Meta computes an album's desired metadata: house policy over the
// accepted snapshot, then pins, then derived fields. Pins that no longer
// apply are returned as errors.
func (p Policy) Meta(a *Album) (*meta.Album, []error) {
	m := p.Upstream(a)
	trackIndex := map[int64]int{}
	for i, t := range a.Tracks {
		trackIndex[t.Row.ID] = i
	}
	var errs []error
	for _, pin := range a.Pins {
		var err error
		if !pin.TrackID.Valid {
			err = m.Set(pin.Field, pin.Value)
		} else if i, ok := trackIndex[pin.TrackID.Int64]; ok {
			err = m.Tracks[i].Set(pin.Field, pin.Value)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("pin %s: %w", pin.Field, err))
		}
	}
	m.Derive()
	return m, errs
}

// Desired computes an album's desired metadata, paths, and tags. The
// embedded cover is not included; it depends on the cover file.
func (p Policy) Desired(a *Album) *Desired {
	m, pinErrs := p.Meta(a)
	d := &Desired{Meta: m, PinErrs: pinErrs}

	d.Paths = p.Renderer.Album(m, a.Edition, MasterExt)
	d.Tags = make([]map[string][]string, len(a.Tracks))
	for i, t := range m.Tracks {
		tags := m.Tags(t)
		if p.ReplayGain {
			if an := a.Tracks[i].Analysis; an != nil && an.SettingsKey == rsgain.SettingsKey {
				addGain(tags, an)
			} else {
				d.NeedsAnalysis = true
			}
		}
		d.Tags[i] = tags
	}
	return d
}

func addGain(tags map[string][]string, an *dbq.Analysis) {
	set := func(field, v string) {
		f, _ := meta.Lookup(field)
		tags[f.Tags[0]] = []string{v}
	}
	set("rg_track_gain", rsgain.FormatGain(an.TrackGain))
	set("rg_track_peak", rsgain.FormatPeak(an.TrackPeak))
	set("rg_album_gain", rsgain.FormatGain(an.AlbumGain))
	set("rg_album_peak", rsgain.FormatPeak(an.AlbumPeak))
}

// WithAnalysis returns desired tags with gain from fresh results, for an
// album measured in this run.
func WithAnalysis(tags map[string][]string, r rsgain.Result) map[string][]string {
	out := maps.Clone(tags)
	addGain(out, &dbq.Analysis{TrackGain: r.TrackGain, TrackPeak: r.TrackPeak, AlbumGain: r.AlbumGain, AlbumPeak: r.AlbumPeak})
	return out
}

// CoverPath returns the desired cover path in an album directory for an
// image format.
func CoverPath(dir, format string) string {
	return filepath.Join(dir, art.CoverStem+art.Ext(format))
}

// AssetPath returns an asset's desired path, given the album's desired
// directory and track paths.
func (a *Album) AssetPath(asset dbq.Asset, dir string, trackPaths []string) string {
	switch asset.Kind {
	case Paired:
		for i, t := range a.Tracks {
			if t.Row.ID == asset.TrackID.Int64 && i < len(trackPaths) && trackPaths[i] != "" {
				p := trackPaths[i]
				return strings.TrimSuffix(p, filepath.Ext(p)) + strings.ToLower(filepath.Ext(asset.Name))
			}
		}
		return asset.Path
	default:
		return filepath.Join(dir, asset.Name)
	}
}

// SameTags reports whether two tag maps hold the same tags and values.
func SameTags(a, b map[string][]string) bool {
	return maps.EqualFunc(a, b, slices.Equal[[]string])
}

// TagDiff lists the tag names whose values differ between a and b, sorted.
func TagDiff(a, b map[string][]string) []string {
	var out []string
	for k, v := range a {
		if !slices.Equal(v, b[k]) {
			out = append(out, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}
