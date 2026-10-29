// Package catalog loads albums from the library database and works out
// each track's MusicBrainz values, effective values, and overrides.
package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"time"

	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
)

// Album is one album: a directory of tracks and, unless it is local, the
// cached MusicBrainz release it matches.
type Album struct {
	ID int64
	// Path is the album directory relative to the master root.
	Path    string
	AddedAt string
	// ReleaseID is "" for a local album.
	ReleaseID string
	// Release is the cached release, nil for a local album.
	Release   *mb.Release
	FetchedAt string
	Tracks    []*Track
}

// Track is one track and its stored field values.
type Track struct {
	ID int64
	// File is the path relative to the album directory.
	File           string
	ReleaseTrackID string
	AudioID        string
	Length         time.Duration
	SampleRate     int
	BitDepth       int
	Channels       int
	Fields         map[string]Field
	// Gain is the stored ReplayGain, nil when none is recorded for the
	// track's current audio.
	Gain *dbq.Gain
}

// Field is one stored field value.
type Field struct {
	Values   []string
	Override bool
}

// Local reports whether the album has no MusicBrainz release.
func (a *Album) Local() bool { return a.ReleaseID == "" }

// TrackPath returns a track's path relative to the master root.
func (a *Album) TrackPath(t *Track) string { return path.Join(a.Path, t.File) }

// Values returns a track's effective values, without derived fields.
func (t *Track) Values() meta.Values {
	v := meta.Values{}
	for name, f := range t.Fields {
		v.Set(name, f.Values...)
	}
	return v
}

// Overrides returns a track's overridden fields and their values.
func (t *Track) Overrides() meta.Values {
	v := meta.Values{}
	for name, f := range t.Fields {
		if f.Override {
			v[name] = f.Values
		}
	}
	return v
}

// Values returns every track's effective values with the derived fields
// set, aligned with Tracks.
func (a *Album) Values() []meta.Values {
	vs := make([]meta.Values, len(a.Tracks))
	for i, t := range a.Tracks {
		vs[i] = t.Values()
	}
	return meta.Derive(vs, a.Media())
}

// Media is the release's medium count, 0 for a local album.
func (a *Album) Media() int {
	if a.Release == nil {
		return 0
	}
	return len(a.Release.Media)
}

// MB returns a track's MusicBrainz values: empty for a local album or a
// track the release does not have.
func (a *Album) MB(t *Track) meta.Values {
	if a.Release == nil || t.ReleaseTrackID == "" {
		return meta.Values{}
	}
	v, ok := meta.FromRelease(a.Release, t.ReleaseTrackID)
	if !ok {
		return meta.Values{}
	}
	return v
}

// Classify turns a track's wanted effective values into stored fields
// against its MusicBrainz values: a field is an override exactly when it
// differs from MusicBrainz. Fields empty in both are left out.
func Classify(mbv, want meta.Values) map[string]Field {
	out := map[string]Field{}
	for _, f := range meta.StoredFields() {
		w, m := want[f.Name], mbv[f.Name]
		if len(w) == 0 && len(m) == 0 {
			continue
		}
		out[f.Name] = Field{Values: w, Override: !meta.Equal(w, m)}
	}
	return out
}

// Load reads every album with its tracks, fields, gain, and release.
func Load(ctx context.Context, q *dbq.Queries) ([]*Album, error) {
	albums, err := q.ListAlbums(ctx)
	if err != nil {
		return nil, fmt.Errorf("list albums: %w", err)
	}
	tracks, err := q.ListTracks(ctx)
	if err != nil {
		return nil, fmt.Errorf("list tracks: %w", err)
	}
	fields, err := q.ListFields(ctx)
	if err != nil {
		return nil, fmt.Errorf("list fields: %w", err)
	}
	gains, err := q.ListGain(ctx)
	if err != nil {
		return nil, fmt.Errorf("list gain: %w", err)
	}
	releases, err := q.ListReleases(ctx)
	if err != nil {
		return nil, fmt.Errorf("list releases: %w", err)
	}
	return assemble(albums, tracks, fields, gains, releases)
}

// LoadAlbum reads one album.
func LoadAlbum(ctx context.Context, q *dbq.Queries, id int64) (*Album, error) {
	album, err := q.GetAlbum(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load album %d: %w", id, err)
	}
	tracks, err := q.ListAlbumTracks(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list tracks: %w", err)
	}
	fields, err := q.ListAlbumFields(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list fields: %w", err)
	}
	gains, err := q.ListAlbumGain(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("list gain: %w", err)
	}
	var releases []dbq.Release
	if album.ReleaseID.Valid {
		r, err := q.GetRelease(ctx, album.ReleaseID.String)
		if err != nil {
			return nil, fmt.Errorf("load release %s: %w", album.ReleaseID.String, err)
		}
		releases = append(releases, r)
	}
	out, err := assemble([]dbq.Album{album}, tracks, fields, gains, releases)
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

func assemble(albums []dbq.Album, tracks []dbq.Track, fields []dbq.Field, gains []dbq.Gain, releases []dbq.Release) ([]*Album, error) {
	decoded := map[string]*mb.Release{}
	fetched := map[string]string{}
	for _, r := range releases {
		rel, err := mb.Decode([]byte(r.Data))
		if err != nil {
			return nil, fmt.Errorf("cached release %s: %w", r.ID, err)
		}
		decoded[r.ID], fetched[r.ID] = rel, r.FetchedAt
	}

	byID := map[int64]*Album{}
	out := make([]*Album, 0, len(albums))
	for _, a := range albums {
		al := &Album{ID: a.ID, Path: a.Path, AddedAt: a.AddedAt, ReleaseID: a.ReleaseID.String}
		if al.ReleaseID != "" {
			al.Release, al.FetchedAt = decoded[al.ReleaseID], fetched[al.ReleaseID]
		}
		byID[a.ID] = al
		out = append(out, al)
	}

	trackByID := map[int64]*Track{}
	for _, t := range tracks {
		al, ok := byID[t.AlbumID]
		if !ok {
			continue
		}
		tr := &Track{
			ID: t.ID, File: t.File, ReleaseTrackID: t.ReleaseTrackID, AudioID: t.AudioID,
			Length:     time.Duration(t.LengthMs) * time.Millisecond,
			SampleRate: int(t.SampleRate), BitDepth: int(t.BitDepth), Channels: int(t.Channels),
			Fields: map[string]Field{},
		}
		al.Tracks = append(al.Tracks, tr)
		trackByID[t.ID] = tr
	}
	for _, f := range fields {
		tr, ok := trackByID[f.TrackID]
		if !ok {
			continue
		}
		vals, err := DecodeValue(f.Value)
		if err != nil {
			return nil, fmt.Errorf("track %d field %s: %w", f.TrackID, f.Field, err)
		}
		tr.Fields[f.Field] = Field{Values: vals, Override: f.Override != 0}
	}
	for _, g := range gains {
		if tr, ok := trackByID[g.TrackID]; ok && g.AudioID == tr.AudioID {
			tr.Gain = &g
		}
	}
	return out, nil
}

// SaveFields replaces a track's stored fields.
func SaveFields(ctx context.Context, q *dbq.Queries, trackID int64, fields map[string]Field) error {
	if err := q.DeleteTrackFields(ctx, trackID); err != nil {
		return fmt.Errorf("clear fields of track %d: %w", trackID, err)
	}
	for name, f := range fields {
		var override int64
		if f.Override {
			override = 1
		}
		err := q.SetField(ctx, dbq.SetFieldParams{TrackID: trackID, Field: name, Value: EncodeValue(f.Values), Override: override})
		if err != nil {
			return fmt.Errorf("set %s of track %d: %w", name, trackID, err)
		}
	}
	return nil
}

// CachedRelease returns a cached release and when it was fetched, or nil
// when it is not cached.
func CachedRelease(ctx context.Context, q *dbq.Queries, id string) (*mb.Release, string, error) {
	row, err := q.GetRelease(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("read cached release %s: %w", id, err)
	}
	r, err := mb.Decode([]byte(row.Data))
	if err != nil {
		return nil, "", fmt.Errorf("cached release %s: %w", id, err)
	}
	return r, row.FetchedAt, nil
}

// EncodeValue encodes a field value for storage.
func EncodeValue(vals []string) string {
	if vals == nil {
		vals = []string{}
	}
	b, err := json.Marshal(vals)
	if err != nil {
		panic(err) // a []string always marshals
	}
	return string(b)
}

// DecodeValue decodes a stored field value.
func DecodeValue(s string) ([]string, error) {
	var vals []string
	if err := json.Unmarshal([]byte(s), &vals); err != nil {
		return nil, fmt.Errorf("decode value: %w", err)
	}
	return vals, nil
}

// Now is the timestamp format the database stores.
func Now() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

// NewAlbum is an album to record.
type NewAlbum struct {
	// ReleaseID is "" for a local album; otherwise the release must be
	// cached.
	ReleaseID string
	Path      string
	Tracks    []NewTrack
}

// NewTrack is a track to record.
type NewTrack struct {
	File           string
	ReleaseTrackID string
	AudioID        string
	Length         time.Duration
	SampleRate     int
	BitDepth       int
	Channels       int
	Fields         map[string]Field
}

// AddAlbum records an album with its tracks and fields, returning its ID.
func AddAlbum(ctx context.Context, q *dbq.Queries, a NewAlbum) (int64, error) {
	release := sql.NullString{String: a.ReleaseID, Valid: a.ReleaseID != ""}
	id, err := q.InsertAlbum(ctx, dbq.InsertAlbumParams{ReleaseID: release, Path: a.Path, AddedAt: Now()})
	if err != nil {
		return 0, fmt.Errorf("record album %s: %w", a.Path, err)
	}
	for _, t := range a.Tracks {
		tid, err := q.InsertTrack(ctx, dbq.InsertTrackParams{
			AlbumID: id, File: t.File, ReleaseTrackID: t.ReleaseTrackID, AudioID: t.AudioID,
			LengthMs: t.Length.Milliseconds(), SampleRate: int64(t.SampleRate),
			BitDepth: int64(t.BitDepth), Channels: int64(t.Channels),
		})
		if err != nil {
			return 0, fmt.Errorf("record %s: %w", path.Join(a.Path, t.File), err)
		}
		if err := SaveFields(ctx, q, tid, t.Fields); err != nil {
			return 0, err
		}
	}
	return id, nil
}

// Rematch works out a track's values when its album moves to another
// release: a field whose wanted value differs from the old release's is an
// override and stays; every other field takes the new release's value.
func Rematch(oldMB, newMB, want meta.Values) meta.Values {
	out := meta.Values{}
	for _, f := range meta.StoredFields() {
		if !meta.Equal(want[f.Name], oldMB[f.Name]) {
			out.Set(f.Name, want[f.Name]...)
		} else {
			out.Set(f.Name, newMB[f.Name]...)
		}
	}
	return out
}
