// Package cache stores what turnip can recompute: MusicBrainz releases,
// ReplayGain measurements, and Cover Art Archive images, under
// $XDG_CACHE_HOME/turnip. Nothing here is needed to read or play an album.
package cache

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/mb"
)

// Cache is a cache directory. Its zero value is unusable; use Default or
// set Dir.
type Cache struct {
	Dir string
}

// Default returns the cache at $XDG_CACHE_HOME/turnip.
func Default() (Cache, error) {
	dir, err := config.XDGDir("XDG_CACHE_HOME", ".cache")
	if err != nil {
		return Cache{}, err
	}
	return Cache{Dir: filepath.Join(dir, "turnip")}, nil
}

// Get reads a cache entry by its path relative to the cache directory. A
// missing entry is nil with no error.
func (c Cache) Get(rel string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(c.Dir, rel))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read cache: %w", err)
	}
	return data, nil
}

// Put writes a cache entry, replacing it atomically.
func (c Cache) Put(rel string, data []byte) error {
	path := filepath.Join(c.Dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("write cache: %w", err)
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	tmp := path + ".tmp-" + hex.EncodeToString(b[:])
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("write cache: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write cache: %w", err)
	}
	return nil
}

// GetJSON decodes a JSON entry into v, reporting whether it was there.
func (c Cache) GetJSON(rel string, v any) (bool, error) {
	data, err := c.Get(rel)
	if err != nil || data == nil {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		// A corrupt entry is a miss; it is recomputed and replaced.
		return false, nil
	}
	return true, nil
}

// PutJSON writes v as a JSON entry.
func (c Cache) PutJSON(rel string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return c.Put(rel, append(data, '\n'))
}

// ReleasePath is the entry for a release.
func ReleasePath(id string) string { return filepath.Join("releases", id+".json") }

// ReleaseSource fetches a release with its raw JSON.
type ReleaseSource interface {
	Release(ctx context.Context, id string) (*mb.Release, []byte, error)
}

// Release is a release with the JSON it was decoded from.
type Release struct {
	*mb.Release
	Raw []byte
	// Fetched is set when it came from MusicBrainz rather than the cache,
	// and Cached is what the cache held, if anything.
	Fetched bool
	Cached  *mb.Release
}

// Releases reads releases from the cache, fetching on a miss. It never
// writes the cache: a fetched release is stored only once a write that
// uses it is approved (PutRelease).
type Releases struct {
	Cache  Cache
	Source ReleaseSource
}

// Get returns a release, from the cache when it is there and refresh is
// false, else from the source.
func (r Releases) Get(ctx context.Context, id string, refresh bool) (*Release, error) {
	raw, err := r.Cache.Get(ReleasePath(id))
	if err != nil {
		return nil, err
	}
	var cached *mb.Release
	if raw != nil {
		if cached, err = mb.Decode(raw); err != nil {
			cached = nil
		}
	}
	if cached != nil && !refresh {
		return &Release{Release: cached, Raw: raw, Cached: cached}, nil
	}
	rel, fresh, err := r.Source.Release(ctx, id)
	if err != nil {
		return nil, err
	}
	return &Release{Release: rel, Raw: fresh, Fetched: true, Cached: cached}, nil
}

// PutRelease stores a release's JSON.
func (c Cache) PutRelease(id string, raw []byte) error {
	return c.Put(ReleasePath(id), raw)
}
