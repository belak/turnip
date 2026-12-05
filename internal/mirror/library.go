package mirror

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
)

// Sync is a whole mirror's plan: one plan for each album with work or
// errors, then one for each mirror directory whose album is gone.
type Sync struct {
	Settings Settings
	Library  string
	Plans    []*Plan
	// UpToDate counts the albums with nothing to do.
	UpToDate int
	Warnings []string
	Screen   review.Library

	snapshots *Snapshots
	// sources are the source stats each plan's snapshot is saved with.
	sources map[string][]Entry
}

// Done saves the snapshot of a plan's album once it is applied, so the
// next sync can skip it. It is for Executor.Done.
func (s *Sync) Done(p *Plan) error {
	src, ok := s.sources[p.Rel]
	if s.snapshots == nil || !ok || p.Source == "" {
		return nil
	}
	return s.snapshots.Save(p.Rel, src)
}

// Changes reports whether applying the sync does anything.
func (s *Sync) Changes() bool {
	return slices.ContainsFunc(s.Plans, func(p *Plan) bool { return len(p.Errors) == 0 && p.Changes() })
}

// Syncer plans a sync. Read reads a library album.
type Syncer struct {
	Settings Settings
	Library  string
	Read     func(ctx context.Context, dir string) (*inspect.Album, error)
	// Snapshots, when set, skip the albums nothing has touched since they
	// were last in sync, and record the albums found in sync. An album
	// with warnings is not recorded, so they show again.
	Snapshots *Snapshots
	// Progress, when set, hears the albums as they are read.
	Progress retag.Progress
}

// Albums lists the album directories under root, relative to it with
// forward slashes: every directory holding FLAC files. Hidden directories,
// such as import's staging, are left out.
func Albums(root string) ([]string, error) {
	return dirs(root, func(names []string) bool { return slices.ContainsFunc(names, inspect.IsAudio) })
}

// MirrorDirs lists the directories under a mirror root that hold files
// other than hidden ones, relative to it with forward slashes. Hidden
// directories, such as a player's own, are left out.
func MirrorDirs(root string) ([]string, error) {
	return dirs(root, func(names []string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return !strings.HasPrefix(n, ".") })
	})
}

// dirs walks root for the directories whose file names keep accepts.
func dirs(root string, keep func(names []string) bool) ([]string, error) {
	var out []string
	var names []string
	var cur string
	flush := func() {
		if cur != "" && keep(names) {
			out = append(out, cur)
		}
		names = nil
	}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		dir, err := filepath.Rel(root, filepath.Dir(p))
		if err != nil || dir == "." {
			return err
		}
		if rel := filepath.ToSlash(dir); rel != cur {
			flush()
			cur = rel
		}
		names = append(names, d.Name())
		return nil
	})
	flush()
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", root, err)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// Plan plans the sync: it reads the mirror directories whose album is gone
// first, so a moved album's files can move with it, then each album.
func (y *Syncer) Plan(ctx context.Context) (*Sync, error) {
	s := y.Settings
	sync := &Sync{Settings: s, Library: y.Library, snapshots: y.Snapshots, sources: map[string][]Entry{}}
	albums, err := Albums(y.Library)
	if err != nil {
		return nil, err
	}
	mirrored, err := MirrorDirs(s.Root)
	if err != nil {
		return nil, err
	}
	// An unmounted library reads as empty, and would remove the mirror.
	if len(albums) == 0 && len(mirrored) > 0 {
		return nil, fmt.Errorf("the library at %s has no albums; is it mounted?", y.Library)
	}

	isAlbum := map[string]bool{}
	for _, rel := range albums {
		isAlbum[rel] = true
	}
	var orphans []*Dest
	var orphanRels []string
	elsewhere := map[string][]DestFile{}
	for _, rel := range mirrored {
		if isAlbum[rel] {
			continue
		}
		d, err := ReadDest(s.Root, rel)
		if err != nil {
			return nil, err
		}
		orphans, orphanRels = append(orphans, d), append(orphanRels, rel)
		for _, f := range d.Files {
			if id := f.Source(); id != "" {
				elsewhere[id] = append(elsewhere[id], f)
			}
		}
	}

	// Album paths that differ only in case are one directory on a FAT
	// player.
	folded := map[string][]string{}
	for _, rel := range albums {
		folded[strings.ToLower(rel)] = append(folded[strings.ToLower(rel)], rel)
	}

	claimed := map[string]bool{}
	if y.Progress != nil {
		y.Progress.Step("read", plural(len(albums), "album", "albums"), len(albums))
	}
	for _, rel := range albums {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if y.Progress != nil {
			y.Progress.Item(rel)
		}
		dir := filepath.Join(y.Library, filepath.FromSlash(rel))
		if same := folded[strings.ToLower(rel)]; len(same) > 1 {
			sync.add(failed(s, rel, dir, fmt.Sprintf("%s differ only in case, which FAT file systems do not tell apart", strings.Join(same, " and "))))
			continue
		}
		var source []Entry
		if y.Snapshots != nil {
			src, fresh, err := y.Snapshots.Check(rel)
			if err != nil {
				sync.add(failed(s, rel, dir, err.Error()))
				continue
			}
			if fresh {
				sync.UpToDate++
				continue
			}
			source = src
		}
		a, err := y.Read(ctx, dir)
		if err != nil {
			sync.add(failed(s, rel, dir, err.Error()))
			continue
		}
		in, err := Load(Input{Settings: s, Source: a, Rel: rel, Elsewhere: elsewhere})
		if err != nil {
			sync.add(failed(s, rel, dir, err.Error()))
			continue
		}
		p := Make(in)
		for _, c := range p.Claimed {
			claimed[c] = true
		}
		for id, fs := range elsewhere {
			elsewhere[id] = slices.DeleteFunc(fs, func(f DestFile) bool { return claimed[f.path()] })
		}
		if y.Snapshots != nil {
			sync.sources[rel] = source
			if len(p.Errors)+len(p.Warnings) == 0 && !p.Changes() {
				if err := y.Snapshots.Save(rel, source); err != nil {
					return nil, err
				}
			}
		}
		sync.add(p)
	}

	for i, d := range orphans {
		d.Files = slices.DeleteFunc(d.Files, func(f DestFile) bool { return claimed[f.path()] })
		sync.add(Make(Input{Settings: s, Rel: orphanRels[i], Dest: d}))
	}
	sync.screen()
	return sync, nil
}

// failed is the plan of an album that could not be planned.
func failed(s Settings, rel, dir, why string) *Plan {
	p := &Plan{Rel: rel, Source: dir, Dir: filepath.Join(s.Root, filepath.FromSlash(rel)), Encoder: s.Encoder(), Errors: []string{why}}
	p.Screen = review.Album{From: p.Dir, To: p.Dir, Errors: p.Errors}
	return p
}

// add keeps a plan with work or errors, and counts the others up to date.
// Warnings are kept either way.
func (s *Sync) add(p *Plan) {
	for _, w := range p.Warnings {
		s.Warnings = append(s.Warnings, p.Rel+": "+w)
	}
	if len(p.Errors) == 0 && !p.Changes() {
		if p.Source != "" {
			s.UpToDate++
		}
		return
	}
	s.Plans = append(s.Plans, p)
}

func (s *Sync) screen() {
	l := review.Library{
		Header:   "mirror " + s.Settings.Name,
		From:     s.Library,
		To:       s.Settings.Root,
		Lines:    []string{s.Settings.Encoder() + ", cover " + artLine(s.Settings)},
		Warnings: s.Warnings,
		UpToDate: s.UpToDate,
	}
	counts := map[string]int{}
	for _, p := range s.Plans {
		l.Albums = append(l.Albums, review.LibraryAlbum{Name: albumName(p), Summary: p.Summary(), Errors: p.Errors, Screen: &p.Screen})
		if len(p.Errors) > 0 {
			continue
		}
		for _, st := range p.Steps() {
			counts[st.Phase] += stepItems(p, st.Phase)
		}
	}
	for _, phase := range []string{"remove", "move", "write", "cover", "cleanup", "encode"} {
		if n, ok := counts[phase]; ok {
			action := retag.Files(n)
			if phase == "cleanup" {
				action = plural(n, "directory", "directories")
			}
			l.Steps = append(l.Steps, review.Step{Phase: phase, Action: action})
		}
	}
	s.Screen = l
}

// albumName names a plan on the sync screen: its path, marked when its
// album is gone.
func albumName(p *Plan) string {
	if p.Source == "" {
		return p.Rel + "/ (no album in the library)"
	}
	return p.Rel
}

func stepItems(p *Plan, phase string) int {
	switch phase {
	case "move":
		return len(p.Moves)
	case "remove":
		return len(p.Remove)
	case "write":
		return len(p.Edits)
	case "encode":
		return len(p.Encode)
	case "cover", "cleanup":
		return 1
	}
	return 0
}
