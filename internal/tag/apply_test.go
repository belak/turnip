package tag_test

import (
	"context"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/tag"
	"github.com/belak/turnip/internal/testkit"
)

// releases is a tag.Releases that records what it was asked for.
type releases struct {
	rel     *mb.Release
	fetched bool
	err     error
	asked   []string
	refresh []bool
}

func (r *releases) Get(_ context.Context, id string, refresh bool) (*cache.Release, error) {
	r.asked, r.refresh = append(r.asked, id), append(r.refresh, refresh)
	if r.err != nil {
		return nil, r.err
	}
	return &cache.Release{Release: r.rel, Fetched: r.fetched}, nil
}

func TestLoad(t *testing.T) {
	ctx := context.Background()
	rel := testkit.Release(1, testkit.ReleaseOpts{Tracks: 1})

	t.Run("a local album has no release", func(t *testing.T) {
		rs := &releases{rel: rel}
		in, err := tag.Load(ctx, rs, tag.Input{Target: tag.Target{Local: true}, Release: rel, Fetched: true})
		assert.NoError(t, err)
		assert.Zero(t, in.Release)
		assert.False(t, in.Fetched)
		assert.Zero(t, rs.asked)
	})

	t.Run("the target's release, refreshed when asked", func(t *testing.T) {
		rs := &releases{rel: rel, fetched: true}
		in, err := tag.Load(ctx, rs, tag.Input{Target: tag.Target{Release: rel.ID}, Refresh: true})
		assert.NoError(t, err)
		assert.Equal(t, rel, in.Release)
		assert.True(t, in.Fetched)
		assert.Equal(t, []string{rel.ID}, rs.asked)
		assert.Equal(t, []bool{true}, rs.refresh)
	})

	t.Run("a missing release names it", func(t *testing.T) {
		rs := &releases{err: mb.ErrNotFound}
		_, err := tag.Load(ctx, rs, tag.Input{Target: tag.Target{Release: rel.ID}})
		assert.IsError(t, err, mb.ErrNotFound)
		assert.Contains(t, err.Error(), "release "+rel.ID)
	})
}
