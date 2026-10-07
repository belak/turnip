package catalog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/query"
)

// TestQueryTiming is the Expr query trial: load a synthetic 100k-track
// catalog from SQLite, compute desired metadata, and filter it. It only
// runs with TURNIP_TRIAL=1 since building the catalog takes a while.
func TestQueryTiming(t *testing.T) {
	if os.Getenv("TURNIP_TRIAL") != "1" {
		t.Skip("set TURNIP_TRIAL=1 to run the 100k-track query trial")
	}
	const albums, perAlbum = 10000, 10
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "turnip.db"))
	assert.NoError(t, err)
	t.Cleanup(func() { d.Close() })

	start := time.Now()
	err = d.Tx(ctx, func(q *dbq.Queries) error {
		for a := range albums {
			id, err := q.InsertAlbum(ctx, dbq.InsertAlbumParams{AddedAt: Now()})
			if err != nil {
				return err
			}
			for n := 1; n <= perAlbum; n++ {
				tags := map[string][]string{
					"ALBUM": {fmt.Sprintf("Album %d", a)}, "ALBUMARTIST": {fmt.Sprintf("Artist %d", a%500)},
					"DATE": {fmt.Sprintf("%d", 1950+a%70)}, "TITLE": {fmt.Sprintf("Allegro %d", n)},
					"ARTIST": {fmt.Sprintf("Artist %d", a%500)}, "TRACKNUMBER": {fmt.Sprint(n)}, "DISCNUMBER": {"1"},
					"MUSICBRAINZ_TRACKID": {"0b2ddc66-6f1e-4c9c-b2ff-4bdbe0e8c1a1"},
				}
				enc := EncodeTags(tags)
				tid, err := q.InsertTrack(ctx, dbq.InsertTrackParams{
					AlbumID: id, Position: int64(n), Path: fmt.Sprintf("Artist %d/Album %d/%02d.flac", a%500, a, n),
					AudioMd5: "x", AppliedTags: enc, ObservedTags: enc, ObservedAt: Now(),
				})
				if err != nil {
					return err
				}
				if err := q.InsertImportTags(ctx, dbq.InsertImportTagsParams{TrackID: tid, Tags: enc, ReadAt: Now()}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	assert.NoError(t, err)
	t.Logf("built %d tracks in %v", albums*perAlbum, time.Since(start))

	r, err := paths.New(config.Default().Paths)
	assert.NoError(t, err)
	pol := Policy{Renderer: r}
	q, err := query.Compile(`albumartist contains "Artist 4" && year >= 2000 && any(tracks, .title matches "(?i)allegro 7")`)
	assert.NoError(t, err)

	start = time.Now()
	all, err := Load(ctx, d.Q)
	assert.NoError(t, err)
	loaded := time.Since(start)

	start = time.Now()
	matched := 0
	for _, a := range all {
		m, _ := pol.Meta(a)
		ok, err := q.Match(query.Env(m, query.Facts{Path: a.Dir(), TrackPaths: a.TrackPaths()}))
		assert.NoError(t, err)
		if ok {
			matched++
		}
	}
	filtered := time.Since(start)

	start = time.Now()
	for _, a := range all {
		pol.Desired(a)
	}
	desired := time.Since(start)
	t.Logf("load %v, metadata+filter %v (%d matched), full desired state with paths %v", loaded, filtered, matched, desired)
}
