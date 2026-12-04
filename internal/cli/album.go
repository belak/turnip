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
)

// session is the config, caches, and the album one command works on.
type session struct {
	cfg      *config.Config
	flac     flac.Helper
	cache    cache.Cache
	releases cache.Releases
	mb       *mb.Client
	album    *inspect.Album
	// cur is the album's turnip.toml, nil when it has none or it was not
	// read.
	cur *intent.Intent
}

// open loads the config and reads the album directory arg selects, with
// its turnip.toml.
func (a *app) open(ctx context.Context, arg string) (*session, error) {
	s, err := a.openAlbum(ctx, arg)
	if err != nil {
		return nil, err
	}
	if err := s.readIntent(); err != nil {
		return nil, err
	}
	return s, nil
}

// openAlbum is open without turnip.toml, for rename, which does not use
// it.
func (a *app) openAlbum(ctx context.Context, arg string) (*session, error) {
	cfg, _, err := a.loadConfig()
	if err != nil {
		return nil, err
	}
	s := &session{cfg: cfg, flac: flac.Helper{Path: cfg.Helpers.FLAC}, mb: a.musicBrainz(cfg)}
	if s.cache, err = cache.Default(); err != nil {
		return nil, failureErr(err)
	}
	s.releases = cache.Releases{Cache: s.cache, Source: s.mb}

	dir, err := inspect.Dir(arg)
	if err != nil {
		return nil, usageErr(err)
	}
	if err := s.read(ctx, dir); err != nil {
		return nil, err
	}
	return s, nil
}

// read reads the album directory. Its turnip.toml is left unread.
func (s *session) read(ctx context.Context, dir string) error {
	al, err := inspect.Read(ctx, dir, inspect.Options{FLAC: s.flac})
	if err != nil {
		return failureErr(err)
	}
	if len(al.Files) == 0 {
		return usageErr(fmt.Errorf("%s: no FLAC files in the album directory", dir))
	}
	s.album = al
	s.cur = nil
	return nil
}

// readIntent parses the album's turnip.toml into s.cur, which stays nil
// when there is none.
func (s *session) readIntent() error {
	text, err := intent.Read(s.album.Dir)
	if err != nil {
		return failureErr(err)
	}
	if text == nil {
		return nil
	}
	if s.cur, err = intent.Parse(text, intent.Files(s.album), s.cfg.Tags.Fields); err != nil {
		return failureErr(fmt.Errorf("%s: %w", s.album.Dir, err))
	}
	return nil
}

// release gets a release for planning: from the cache, else from
// MusicBrainz, which refresh forces.
func (s *session) release(ctx context.Context, id string, refresh bool) (*cache.Release, error) {
	r, err := s.releases.Get(ctx, id, refresh)
	if errors.Is(err, mb.ErrNotFound) {
		return nil, fmt.Errorf("release %s: %w", id, err)
	}
	return r, err
}
