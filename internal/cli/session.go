package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/importer"
	"github.com/belak/turnip/internal/lock"
	"github.com/belak/turnip/internal/paths"
)

// session is an opened config and database for one command.
type session struct {
	cfg      *config.Config
	db       *db.DB
	master   fsafe.Root
	renderer *paths.Renderer
	lock     *lock.Lock
}

func (s *session) Close() {
	if s.db != nil {
		s.db.Close()
	}
	if s.lock != nil {
		_ = s.lock.Release()
	}
}

// openWriter opens a session for a writing run.
func (a *app) openWriter(ctx context.Context) (*session, error) {
	return a.openSession(ctx, false)
}

// openSession loads the config, checks the roots and the helpers the
// master needs, and takes the writer lock. A writing run then opens the
// database, creating and migrating it as needed, and clears the master's
// staging directory. A read-only run (-n, or listing) opens the database
// read-only, or an empty one in memory when there is none, and clears
// nothing.
func (a *app) openSession(ctx context.Context, readOnly bool) (*session, error) {
	cfg, _, err := a.loadConfig(true)
	if err != nil {
		return nil, err
	}
	r, err := paths.New(cfg.Paths)
	if err != nil {
		return nil, usageErr(err)
	}
	master, err := fsafe.NewRoot(cfg.Library.Master)
	if err != nil {
		return nil, usageErr(err)
	}
	helpers := []string{"flac"}
	if cfg.Analysis.ReplayGain {
		helpers = append(helpers, "rsgain")
	}
	for _, h := range helpers {
		if _, err := exec.LookPath(h); err != nil {
			return nil, usageErr(fmt.Errorf("%s is needed and not on PATH; see turnip doctor", h))
		}
	}
	dbPath, err := a.resolveDBPath()
	if err != nil {
		return nil, failureErr(err)
	}
	s := &session{cfg: cfg, master: master, renderer: r}
	if s.lock, err = lock.Acquire(lock.Path(dbPath)); err != nil {
		return nil, failureErr(err)
	}
	if readOnly {
		s.db, err = db.OpenReadOnly(ctx, dbPath)
		if errors.Is(err, db.ErrNotFound) {
			s.db, err = db.OpenMemory(ctx)
		}
		if err != nil {
			s.Close()
			return nil, failureErr(err)
		}
		return s, nil
	}
	if s.db, err = db.Open(ctx, dbPath); err != nil {
		s.Close()
		return nil, failureErr(err)
	}
	if err := master.ClearStaging(); err != nil {
		s.Close()
		return nil, failureErr(err)
	}
	return s, nil
}

// selectAlbums picks the albums PATH arguments name: an album directory
// or any file in it, under the master root. No arguments select every
// album.
func (s *session) selectAlbums(albums []*catalog.Album, args []string) ([]*catalog.Album, error) {
	if len(args) == 0 {
		return albums, nil
	}
	var out []*catalog.Album
	picked := map[int64]bool{}
	for _, arg := range args {
		rel, err := s.masterRel(arg)
		if err != nil {
			return nil, usageErr(err)
		}
		var found *catalog.Album
		for _, al := range albums {
			if rel == al.Path || strings.HasPrefix(rel, al.Path+"/") {
				found = al
				break
			}
		}
		if found == nil {
			return nil, usageErr(fmt.Errorf("%s is not an album in the library", arg))
		}
		if !picked[found.ID] {
			picked[found.ID] = true
			out = append(out, found)
		}
	}
	return out, nil
}

// masterRel resolves a path argument, which may no longer exist, to a
// path relative to the master root.
func (s *session) masterRel(arg string) (string, error) {
	abs, err := filepath.Abs(arg)
	if err != nil {
		return "", err
	}
	// Resolve symlinks in the part of the path that exists.
	rest := ""
	dir := abs
	for {
		real, err := filepath.EvalSymlinks(dir)
		if err == nil {
			abs = filepath.Join(real, rest)
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
	rel, ok := s.master.Rel(abs)
	if !ok {
		return "", fmt.Errorf("%s is not inside the master root %s", arg, s.master.Path)
	}
	return filepath.ToSlash(rel), nil
}

// newWriters builds the planner, executor, and importer for a session,
// with every album in the library known for collision checks.
func (a *app) newWriters(s *session, albums []*catalog.Album) *writers {
	others := map[string]int64{}
	for _, al := range albums {
		others[paths.Fold(al.Path)] = al.ID
	}
	pl := &fix.Planner{
		Root: s.master, Renderer: s.renderer, Art: art.FromConfig(s.cfg.Art),
		ReplayGain: s.cfg.Analysis.ReplayGain, Others: others,
	}
	return &writers{
		s:  s,
		pl: pl,
		ex: &fix.Executor{Root: s.master, DB: s.db},
		im: &importer.Importer{
			Master: s.master, DB: s.db, MB: a.musicBrainz(), Planner: pl,
			Art: art.FromConfig(s.cfg.Art), Sidecars: s.cfg.Sidecars,
		},
	}
}
