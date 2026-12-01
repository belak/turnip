package cache_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/mb"
)

type source map[string]*mb.Release

func (s source) Release(_ context.Context, id string) (*mb.Release, []byte, error) {
	r, ok := s[id]
	if !ok {
		return nil, nil, mb.ErrNotFound
	}
	raw, err := json.Marshal(r)
	return r, raw, err
}

func TestGetPut(t *testing.T) {
	c := cache.Cache{Dir: t.TempDir()}
	data, err := c.Get("gain/x.json")
	assert.NoError(t, err)
	assert.Zero(t, data)

	assert.NoError(t, c.PutJSON("gain/x.json", map[string]int{"a": 1}))
	var got map[string]int
	ok, err := c.GetJSON("gain/x.json", &got)
	assert.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, map[string]int{"a": 1}, got)

	assert.NoError(t, os.WriteFile(filepath.Join(c.Dir, "gain", "bad.json"), []byte("{"), 0o644))
	ok, err = c.GetJSON("gain/bad.json", &got)
	assert.NoError(t, err)
	assert.False(t, ok, "a corrupt entry is a miss")
}

func TestReleases(t *testing.T) {
	ctx := context.Background()
	c := cache.Cache{Dir: t.TempDir()}
	src := source{"r1": {ID: "r1", Title: "Fresh"}}
	rs := cache.Releases{Cache: c, Source: src}

	r, err := rs.Get(ctx, "r1", false)
	assert.NoError(t, err)
	assert.True(t, r.Fetched)
	_, err = os.Stat(filepath.Join(c.Dir, "releases", "r1.json"))
	assert.NoError(t, err, "a fetched release is cached at once")

	r, err = rs.Get(ctx, "r1", false)
	assert.NoError(t, err)
	assert.False(t, r.Fetched)
	assert.Equal(t, "Fresh", r.Title)

	assert.NoError(t, c.PutRelease("r1", []byte(`{"id":"r1","title":"Cached"}`)))
	r, err = rs.Get(ctx, "r1", false)
	assert.NoError(t, err)
	assert.Equal(t, "Cached", r.Title)

	r, err = rs.Get(ctx, "r1", true)
	assert.NoError(t, err)
	assert.True(t, r.Fetched)
	assert.Equal(t, "Fresh", r.Title)
	r, err = rs.Get(ctx, "r1", false)
	assert.NoError(t, err)
	assert.Equal(t, "Fresh", r.Title, "a refresh replaces the cache entry")

	_, err = rs.Get(ctx, "missing", false)
	assert.Error(t, err)
}
