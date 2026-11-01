package importer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/match"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
)

// Edit is an edited library album, not yet recorded.
type Edit struct {
	// Album is the album as edited: new fields, and a new release when it
	// changed.
	Album *catalog.Album
	// Changed is set when anything differs from the library.
	Changed bool
	// ReleaseChanged is set when the album moves to another release or
	// becomes local; json holds a release fetched for it.
	ReleaseChanged bool
	json           []byte
	cached         bool
}

// lookup returns a release from the library's cache or MusicBrainz, with
// its JSON when it was fetched.
func (im *Importer) lookup(ctx context.Context, id string) (*mb.Release, []byte, bool, error) {
	r, _, err := catalog.CachedRelease(ctx, im.DB.Q, id)
	if err != nil || r != nil {
		return r, nil, true, err
	}
	r, data, err := im.MB.Release(ctx, id)
	if err != nil {
		return nil, nil, false, fmt.Errorf("release %s: %w", id, err)
	}
	return r, data, false, nil
}

// releaseUsed reports why release id cannot be used, or "": a release has
// at most one album, since the release cache is shared.
func (im *Importer) releaseUsed(ctx context.Context, id string) (string, error) {
	al, err := im.DB.Q.GetAlbumByRelease(ctx, sql.NullString{String: id, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("release %s is already in the library as %s/", id, al.Path), nil
}

// EditAlbum applies an edit document's values to a library album. release
// is the document's release field: unchanged, "" to make the album local
// (keeping every value), or another release ID or URL to rematch.
func (im *Importer) EditAlbum(ctx context.Context, cur *catalog.Album, release string, want []meta.Values) (*Edit, error) {
	id := ""
	if release != "" {
		var err error
		if id, err = ParseReleaseID(release); err != nil {
			return nil, err
		}
	}
	next := *cur
	e := &Edit{Album: &next}

	newMB := make([]meta.Values, len(cur.Tracks))
	final := make([]meta.Values, len(cur.Tracks))
	rtids := make([]string, len(cur.Tracks))
	for i, t := range cur.Tracks {
		rtids[i] = t.ReleaseTrackID
	}
	switch id {
	case cur.ReleaseID:
		for i, t := range cur.Tracks {
			newMB[i], final[i] = cur.MB(t), want[i]
		}
	case "":
		next.ReleaseID, next.Release = "", nil
		for i := range cur.Tracks {
			newMB[i], final[i], rtids[i] = meta.Values{}, want[i], ""
		}
		e.ReleaseChanged = true
	default:
		used, err := im.releaseUsed(ctx, id)
		if err != nil {
			return nil, err
		}
		if used != "" {
			return nil, errors.New(used)
		}
		r, data, cached, err := im.lookup(ctx, id)
		if err != nil {
			return nil, err
		}
		return rematch(cur, want, r, data, cached)
	}
	return finish(cur, e, newMB, final, rtids), nil
}

// Refresh fetches an album's release again and works out its values from
// the new data: fields that follow MusicBrainz take the new values, and
// overrides stay. Tracks are matched to the new data as an edit's rematch
// does, so a changed track list still fits.
func (im *Importer) Refresh(ctx context.Context, cur *catalog.Album) (*Edit, error) {
	r, data, err := im.MB.Release(ctx, cur.ReleaseID)
	if err != nil {
		return nil, fmt.Errorf("release %s: %w", cur.ReleaseID, err)
	}
	want := make([]meta.Values, len(cur.Tracks))
	for i, t := range cur.Tracks {
		want[i] = t.Values()
	}
	e, err := rematch(cur, want, r, data, false)
	if err != nil {
		return nil, err
	}
	// The new data is recorded even when nothing changed, so the next
	// refresh can skip it.
	e.ReleaseChanged = true
	return e, nil
}

// rematch maps an album's tracks onto release r and works out their values:
// a wanted value that differs from the old release's stays as an override,
// and the rest take r's values.
func rematch(cur *catalog.Album, want []meta.Values, r *mb.Release, data []byte, cached bool) (*Edit, error) {
	values := cur.Values()
	locals := make([]match.Local, len(cur.Tracks))
	for i, t := range cur.Tracks {
		locals[i] = match.Local{Name: t.File, Tags: meta.Tags(values[i]), Length: t.Length}
	}
	m := match.Map(r, locals)
	var problems []string
	for _, i := range m.Unmapped() {
		problems = append(problems, cur.Tracks[i].File+" matches no track")
	}
	for _, ref := range m.Free(r) {
		problems = append(problems, fmt.Sprintf("track %d-%d %q has no file", ref.Disc, ref.Track.Position, ref.Track.Title))
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("%s does not fit: %s", r.Title, strings.Join(problems, "; "))
	}
	next := *cur
	next.ReleaseID, next.Release = r.ID, r
	e := &Edit{Album: &next, ReleaseChanged: r.ID != cur.ReleaseID, json: data, cached: cached}
	newMB := make([]meta.Values, len(cur.Tracks))
	final := make([]meta.Values, len(cur.Tracks))
	for i, t := range cur.Tracks {
		newMB[i], _ = meta.FromRelease(r, m.Tracks[i])
		final[i] = catalog.Rematch(cur.MB(t), newMB[i], want[i])
	}
	return finish(cur, e, newMB, final, m.Tracks), nil
}

// finish builds the edited album's tracks and notes whether anything
// changed.
func finish(cur *catalog.Album, e *Edit, newMB, final []meta.Values, rtids []string) *Edit {
	next := e.Album
	next.Tracks = make([]*catalog.Track, len(cur.Tracks))
	e.Changed = e.ReleaseChanged
	for i, t := range cur.Tracks {
		nt := *t
		nt.ReleaseTrackID = rtids[i]
		nt.Fields = catalog.Classify(newMB[i], final[i])
		next.Tracks[i] = &nt
		if !sameFields(t.Fields, nt.Fields) || nt.ReleaseTrackID != t.ReleaseTrackID {
			e.Changed = true
		}
	}
	return e
}

func sameFields(a, b map[string]catalog.Field) bool {
	if len(a) != len(b) {
		return false
	}
	for k, f := range a {
		g, ok := b[k]
		if !ok || f.Override != g.Override || !meta.Equal(f.Values, g.Values) {
			return false
		}
	}
	return true
}

// Record writes an edit's release and fields to the library.
func (im *Importer) Record(ctx context.Context, e *Edit) error {
	a := e.Album
	return im.DB.Tx(ctx, func(q *dbq.Queries) error {
		if e.ReleaseChanged {
			if a.Release != nil && !e.cached {
				if err := q.PutRelease(ctx, dbq.PutReleaseParams{ID: a.ReleaseID, Data: string(e.json), FetchedAt: catalog.Now()}); err != nil {
					return fmt.Errorf("cache release: %w", err)
				}
			}
			release := sql.NullString{String: a.ReleaseID, Valid: a.ReleaseID != ""}
			if err := q.UpdateAlbumRelease(ctx, dbq.UpdateAlbumReleaseParams{ReleaseID: release, ID: a.ID}); err != nil {
				return fmt.Errorf("record release: %w", err)
			}
			for _, t := range a.Tracks {
				if err := q.UpdateTrackReleaseTrack(ctx, dbq.UpdateTrackReleaseTrackParams{ReleaseTrackID: t.ReleaseTrackID, ID: t.ID}); err != nil {
					return fmt.Errorf("record %s: %w", t.File, err)
				}
			}
		}
		for _, t := range a.Tracks {
			if err := catalog.SaveFields(ctx, q, t.ID, t.Fields); err != nil {
				return err
			}
		}
		return nil
	})
}
