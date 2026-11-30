package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/tag"
)

// session is the config, caches, and the album one command works on.
type session struct {
	cfg      *config.Config
	flac     flac.Helper
	cache    cache.Cache
	releases cache.Releases
	backups  intent.Backups
	mb       *mb.Client
	album    *inspect.Album
	// disk is the album's turnip.toml, nil when it has none, and cur it
	// parsed, nil likewise.
	disk []byte
	cur  *intent.Intent
}

// open loads the config and reads the album directory arg selects, with
// its turnip.toml.
func (a *app) open(ctx context.Context, arg string) (*session, error) {
	return a.openAlbum(ctx, arg, true)
}

// openAlbum is open, reading turnip.toml only when withIntent is set.
func (a *app) openAlbum(ctx context.Context, arg string, withIntent bool) (*session, error) {
	cfg, _, err := a.loadConfig()
	if err != nil {
		return nil, err
	}
	s := &session{cfg: cfg, flac: flac.Helper{Path: cfg.Helpers.FLAC}, mb: a.musicBrainz(cfg)}
	if s.cache, err = cache.Default(); err != nil {
		return nil, failureErr(err)
	}
	if s.backups, err = intent.DefaultBackups(); err != nil {
		return nil, failureErr(err)
	}
	s.releases = cache.Releases{Cache: s.cache, Source: s.mb}

	dir, err := inspect.Dir(arg)
	if err != nil {
		return nil, usageErr(err)
	}
	if err := s.read(ctx, dir, withIntent); err != nil {
		return nil, err
	}
	return s, nil
}

// read reads the album directory and, when withIntent is set, its
// turnip.toml.
func (s *session) read(ctx context.Context, dir string, withIntent bool) error {
	al, err := inspect.Read(ctx, dir, inspect.Options{FLAC: s.flac})
	if err != nil {
		return failureErr(err)
	}
	if len(al.Files) == 0 {
		return usageErr(fmt.Errorf("%s: no FLAC files in the album directory", dir))
	}
	s.album = al
	s.disk, s.cur = nil, nil
	if !withIntent {
		return nil
	}
	if s.disk, err = intent.Read(dir); err != nil {
		return failureErr(err)
	}
	if s.disk != nil {
		cur, err := intent.Parse(s.disk, intentFiles(al), s.cfg.Tags.Fields)
		if err != nil {
			return failureErr(fmt.Errorf("%s: %w", dir, err))
		}
		s.cur = cur
	}
	return nil
}

func intentFiles(a *inspect.Album) []intent.File {
	out := make([]intent.File, len(a.Files))
	for i, f := range a.Files {
		out[i] = intent.File{Name: f.Name, AudioID: f.AudioID}
	}
	return out
}

// release gets a release for planning: from the cache, else from
// MusicBrainz, which counts as a refresh when the album already names it.
func (s *session) release(ctx context.Context, id string, refresh bool) (*cache.Release, bool, error) {
	r, err := s.releases.Get(ctx, id, refresh)
	if errors.Is(err, mb.ErrNotFound) {
		return nil, false, fmt.Errorf("release %s: %w", id, err)
	}
	if err != nil {
		return nil, false, err
	}
	named := (s.cur != nil && s.cur.Release == id) || tag.TagRelease(s.album) == id
	return r, refresh || (r.Fetched && named), nil
}
