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
	"github.com/belak/turnip/internal/intent"
)

// ErrInterrupted reports that the context was cancelled between renames.
// The next run plans the rest.
var ErrInterrupted = errors.New("interrupted")

// Gather reads the facts a plan needs, without following symlinks.
func Gather(n Need) (Facts, error) {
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

// Apply carries out a plan: turnip.toml's headings first, so an
// interrupted rename leaves keys that name the planned files, then extra
// links removed, files renamed in order,
// then the album directory moved and the directories it left empty
// removed. Nothing is ever replaced. Cancelling ctx stops before the next
// step.
func Apply(ctx context.Context, p *Plan) error {
	if len(p.Errors) > 0 {
		return errors.New(strings.Join(p.Errors, "; "))
	}
	if p.Intent != nil {
		if err := intent.Write(p.From, p.Intent); err != nil {
			return err
		}
	}
	for _, name := range p.Unlink {
		if err := os.Remove(filepath.Join(p.From, name)); err != nil {
			return fmt.Errorf("remove the extra name %s: %w", name, err)
		}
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
	if p.From == p.To {
		return nil
	}
	if ctx.Err() != nil {
		return ErrInterrupted
	}
	if err := os.MkdirAll(filepath.Dir(p.To), 0o755); err != nil {
		return err
	}
	same, _, err := fsafe.Linked(p.From, p.To)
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
