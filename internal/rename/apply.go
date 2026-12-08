package rename

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fsafe"
)

// ErrInterrupted reports that the context was cancelled between renames.
// The next run plans the rest.
var ErrInterrupted = errors.New("interrupted")

// Load reads the filesystem facts Needs lists into in.Facts.
func Load(in Input) (Input, error) {
	f, err := gather(Needs(in))
	if err != nil {
		return in, err
	}
	in.Facts = f
	return in, nil
}

// gather reads facts without following symlinks.
func gather(n Need) (Facts, error) {
	f := Facts{Stat: map[string]Stat{}, Dirs: map[string][]string{}}
	for _, path := range n.Stat {
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			f.Stat[path] = Stat{}
			continue
		}
		if err != nil {
			return Facts{}, err
		}
		s := Stat{Exists: true, Dir: info.IsDir(), Symlink: info.Mode()&fs.ModeSymlink != 0}
		if sys, ok := info.Sys().(*syscall.Stat_t); ok {
			s.Dev, s.Ino = uint64(sys.Dev), sys.Ino
		}
		f.Stat[path] = s
	}
	for _, dir := range n.List {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return Facts{}, err
		}
		for _, e := range entries {
			f.Dirs[dir] = append(f.Dirs[dir], e.Name())
		}
	}
	return f, nil
}

// Progress hears each step as it starts, as retag.Progress does.
type Progress interface {
	Step(phase, detail string, items int)
}

// Executor applies rename plans, telling Progress, when set, each step.
type Executor struct {
	Progress Progress
}

func (e Executor) step(phase, detail string) {
	if e.Progress != nil {
		e.Progress.Step(phase, detail, 0)
	}
}

// Apply carries out a plan: files renamed in order, the disc folders
// that leaves empty removed, then the album directory moved and the
// directories it left empty removed. Nothing is
// ever replaced. Cancelling ctx stops before the next step.
func (e Executor) Apply(ctx context.Context, p *Plan) error {
	if len(p.Errors) > 0 {
		return errors.New(strings.Join(p.Errors, "; "))
	}
	if n, _ := renames(p); n > 0 {
		e.step("rename", plural(n, "file", "files"))
	}
	for _, m := range p.Moves {
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		from, to := filepath.Join(p.From, m.From), filepath.Join(p.From, m.To)
		var err error
		if m.Same {
			err = os.Rename(from, to)
		} else {
			err = fsafe.Publish(from, to)
		}
		if err != nil {
			return fmt.Errorf("rename %s: %w", m.From, err)
		}
		crash.Point(crash.PathRenamed)
	}
	if err := removeEmptied(p); err != nil {
		return err
	}
	if p.From == p.To {
		return nil
	}
	if ctx.Err() != nil {
		return ErrInterrupted
	}
	e.step("move", "album")
	if err := os.MkdirAll(filepath.Dir(p.To), 0o755); err != nil {
		return err
	}
	same, err := fsafe.Same(p.From, p.To)
	switch {
	case err == nil && same:
		err = os.Rename(p.From, p.To)
	default:
		err = fsafe.PublishDir(p.From, p.To)
	}
	if err != nil {
		return fmt.Errorf("move %s/: %w", p.From, err)
	}
	crash.Point(crash.AlbumMoved)
	for _, d := range p.Prune {
		entries, err := os.ReadDir(d)
		if err != nil || len(entries) > 0 {
			break
		}
		if err := os.Remove(d); err != nil {
			return fmt.Errorf("remove empty directory: %w", err)
		}
	}
	return nil
}

// removeEmptied removes the disc folders the plan's moves took the last
// files out of.
func removeEmptied(p *Plan) error {
	for _, m := range p.Moves {
		dir, _, nested := strings.Cut(m.From, "/")
		if !nested {
			continue
		}
		d := filepath.Join(p.From, dir)
		entries, err := os.ReadDir(d)
		if err != nil || len(entries) > 0 {
			continue
		}
		if err := os.Remove(d); err != nil {
			return fmt.Errorf("remove empty directory: %w", err)
		}
	}
	return nil
}
