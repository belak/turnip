// Package rename is the rename stage: it plans how an album's audio files
// and its directory are renamed to the path templates under the root.
// Planning is pure. It needs a few facts about the filesystem (what
// exists along the target path, and where the album and root live),
// which Needs lists and Load reads; Apply carries a plan out.
package rename

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/review"
)

// AsidePrefix starts the temporary name a file takes to break a cycle of
// renames. The rest is a hash of its final name, so the next run can
// finish an interrupted swap.
const AsidePrefix = ".turnip-swap-"

// Aside returns the temporary name for a file whose final name is name,
// with its extension, so it is still read as audio.
func Aside(name string) string {
	sum := sha256.Sum256([]byte(name))
	return AsidePrefix + hex.EncodeToString(sum[:8]) + strings.ToLower(filepath.Ext(name))
}

// Input is everything a rename plan depends on.
type Input struct {
	Album *inspect.Album
	// Values are each file's fields with derived fields set, aligned with
	// the album's files: from the tags (FromTags) when rename runs alone,
	// or tag's planned fields inside fix.
	Values []meta.Values
	// Overrides are turnip.toml's path values for each file, aligned with
	// the album's files (intent.PathLayers): what the path template sees
	// over Values. Nil when there are none.
	Overrides []meta.Layer
	// Root is the absolute, symlink-free root the album moves under.
	Root  string
	Paths *paths.Renderer
	// Facts are what Load read for Needs.
	Facts Facts
	// Copy is set when the album is copied under the root before it
	// moves, as import does: its own filesystem and parents do not matter.
	Copy bool
}

// Facts are what the plan knows about the filesystem.
type Facts struct {
	// Stat holds the stat of each path asked for, by absolute path.
	Stat map[string]Stat
	// Dirs holds the entries of each directory asked for.
	Dirs map[string][]string
}

// Stat is one path's lstat. A path that does not exist has Exists false.
type Stat struct {
	Exists  bool
	Dir     bool
	Symlink bool
	Dev     uint64
	Ino     uint64
}

// Need lists the paths a plan needs facts about.
type Need struct {
	Stat []string
	List []string
}

// Move is one rename inside the album directory, by file name.
type Move struct {
	From, To string
	// Same is set when both names are one file, as a case-only rename on
	// a case-insensitive filesystem.
	Same bool
}

// Plan is the rename stage's work for one album.
type Plan struct {
	// From is the album directory now and To where it goes, both
	// absolute; equal when it stays. Target is the template's directory
	// even when an error keeps the album where it is.
	From, To string
	Target   string
	// Moves are the file renames inside From, in order.
	Moves []Move
	// Prune lists the directories under the root, nearest first, to
	// remove if the move leaves them empty.
	Prune []string
	// Names holds each file's final name, aligned with the album's files.
	Names  []string
	Errors []string
	Screen review.Album
}

// Changes reports whether applying the plan changes anything.
func (p *Plan) Changes() bool {
	return p.From != p.To || len(p.Moves) > 0
}

// FromTags returns each file's fields as its tags give them, with the
// derived fields set the way tag sets them.
func FromTags(a *inspect.Album) []meta.Values {
	vals := make([]meta.Values, len(a.Files))
	media := 0
	for i, f := range a.Files {
		vals[i] = f.Values
		for _, t := range []string{"DISCTOTAL", "TOTALDISCS"} {
			if v := f.Tags[t]; len(v) > 0 {
				media = max(media, meta.ParseInt(v[0]))
			}
		}
	}
	return meta.Derive(vals, media)
}

// render renders each file's target, relative to the root, keeping each
// file's extension.
func render(in Input) *paths.AlbumPaths {
	exts := make([]string, len(in.Album.Files))
	for i, f := range in.Album.Files {
		exts[i] = strings.ToLower(filepath.Ext(f.Name))
	}
	return in.Paths.Album(PathValues(in.Values, in.Overrides), exts)
}

// PathValues returns the values the path template sees: each file's
// values with its path overrides over them.
func PathValues(values []meta.Values, overrides []meta.Layer) []meta.Values {
	if overrides == nil {
		return values
	}
	out := make([]meta.Values, len(values))
	for i, v := range values {
		out[i] = meta.Resolve(v, overrides[i])
	}
	return out
}

// Needs lists the facts Make needs: the album directory and the root,
// and every directory along the target path.
func Needs(in Input) Need {
	n := Need{Stat: []string{in.Album.Dir, in.Root}}
	r := render(in)
	if r.Dir == "" {
		return n
	}
	cur := in.Root
	n.List = append(n.List, cur)
	for _, part := range strings.Split(r.Dir, string(filepath.Separator)) {
		cur = filepath.Join(cur, part)
		n.Stat = append(n.Stat, cur)
		n.List = append(n.List, cur)
	}
	return n
}

// Make plans the renames.
func Make(in Input) *Plan {
	a := in.Album
	p := &Plan{From: a.Dir, To: a.Dir, Names: make([]string, len(a.Files))}
	fail := func(format string, args ...any) { p.Errors = append(p.Errors, fmt.Sprintf(format, args...)) }

	r := render(in)
	for i, err := range r.TrackErrs {
		if err != nil {
			fail("%s: %v", a.Files[i].Name, err)
		}
	}
	for _, err := range r.Errs {
		fail("%v", err)
	}
	for i, f := range a.Files {
		p.Names[i] = f.Name
	}
	for i, rel := range r.Tracks {
		if rel != "" {
			p.Names[i] = filepath.Base(rel)
		}
	}
	if r.Dir != "" {
		p.Target = filepath.Join(in.Root, r.Dir)
	}
	if len(p.Errors) == 0 && r.Dir != "" {
		p.To = p.Target
		checkDir(in, p, fail)
	}
	if len(p.Errors) == 0 {
		planMoves(in, p, fail)
	}
	if len(p.Errors) > 0 {
		p.To, p.Moves, p.Prune = p.From, nil, nil
	}
	screen(in, p)
	return p
}

// checkDir checks the album directory's move.
func checkDir(in Input, p *Plan, fail func(string, ...any)) {
	from, to := p.From, p.To
	if from == to {
		return
	}
	st := in.Facts.Stat
	if rel, err := filepath.Rel(from, to); err == nil && !strings.HasPrefix(rel, "..") {
		fail("%s/ is inside the album directory %s/", to, from)
		return
	}
	if src, root := st[from], st[in.Root]; !in.Copy && src.Dev != root.Dev {
		fail("%s/ is on another filesystem from the root %s; turnip does not move albums across filesystems", from, in.Root)
		return
	}
	// Every existing directory along the target, under the root.
	rel, _ := filepath.Rel(in.Root, to)
	cur := in.Root
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		parent := cur
		cur = filepath.Join(cur, part)
		s := st[cur]
		if s.Symlink {
			fail("%s is a symlink; turnip does not follow symlinks", cur)
			return
		}
		last := i == len(parts)-1
		self := s.Dev == st[from].Dev && s.Ino == st[from].Ino
		if last && s.Exists && !self {
			fail("%s/ already exists", to)
			return
		}
		if s.Exists && !s.Dir {
			fail("%s is not a directory", cur)
			return
		}
		for _, name := range in.Facts.Dirs[parent] {
			other := filepath.Join(parent, name)
			isSource := last && other == from
			if name != part && paths.Fold(name) == paths.Fold(part) && !isSource {
				fail("%s collides with %s, which differs only in case or Unicode form", cur, other)
				return
			}
		}
		if !s.Exists {
			break
		}
	}
	// Directories the move may leave empty: the old parents under the
	// root.
	if rel, err := filepath.Rel(in.Root, filepath.Dir(from)); err == nil && !in.Copy && rel != "." && !strings.HasPrefix(rel, "..") {
		for d := filepath.Dir(from); d != in.Root; d = filepath.Dir(d) {
			p.Prune = append(p.Prune, d)
		}
	}
}

// planMoves orders the file renames: a file moves once its new name is
// free, and a cycle is broken by moving one file aside first.
func planMoves(in Input, p *Plan, fail func(string, ...any)) {
	a := in.Album

	type pending struct{ from, to string }
	var todo []pending
	targets := map[string]string{}
	for i, f := range a.Files {
		to := p.Names[i]
		if prev, ok := targets[paths.Fold(to)]; ok {
			fail("%s and %s would both be named %s", prev, f.Name, to)
			continue
		}
		targets[paths.Fold(to)] = f.Name
		if strings.HasPrefix(f.Name, AsidePrefix) && f.Name != Aside(to) {
			fail("%s is left from an interrupted rename but matches no planned name; rename it by hand", f.Name)
			continue
		}
		if f.Name != to {
			todo = append(todo, pending{from: f.Name, to: to})
		}
	}
	if len(p.Errors) > 0 {
		return
	}
	slices.SortFunc(todo, func(x, y pending) int { return cmp.Compare(x.from, y.from) })

	for len(todo) > 0 {
		sources := map[string]int{}
		for i, t := range todo {
			sources[paths.Fold(t.from)] = i
		}
		moved := false
		for i, t := range todo {
			if j, busy := sources[paths.Fold(t.to)]; busy && j != i {
				continue
			}
			same := paths.Fold(t.from) == paths.Fold(t.to)
			p.Moves = append(p.Moves, Move{From: t.from, To: t.to, Same: same})
			todo = slices.Delete(todo, i, i+1)
			moved = true
			break
		}
		if !moved {
			t := &todo[0]
			aside := Aside(t.to)
			p.Moves = append(p.Moves, Move{From: t.from, To: aside})
			t.from = aside
		}
	}
}

func screen(in Input, p *Plan) {
	a := in.Album
	s := review.Album{From: p.From, To: p.To, Errors: p.Errors}
	if len(in.Values) > 0 {
		v := in.Values[0]
		s.Header = strings.Join(slices.DeleteFunc([]string{v.Get("album"), v.Get("albumartist")}, func(x string) bool { return x == "" }), " | ")
	}
	for _, i := range meta.Order(in.Values, p.Names) {
		f := a.Files[i]
		t := review.Track{From: f.Name, To: p.Names[i], Format: inspect.Format(f.Name), Length: f.Audio.Length}
		s.Tracks = append(s.Tracks, t)
	}
	s.Steps = steps(in, p)
	p.Screen = s
}

// renames counts the files a plan gives their final names, and lists
// those that first move aside to a temporary one.
func renames(p *Plan) (n int, swapped []string) {
	for _, m := range p.Moves {
		if strings.HasPrefix(m.To, AsidePrefix) {
			swapped = append(swapped, m.From)
		} else {
			n++
		}
	}
	return n, swapped
}

// steps are the renames inside the album directory, then its move, with
// the other files that go along and the directories it may leave empty.
// Import plans the rip with Copy and names the files that go itself.
func steps(in Input, p *Plan) []review.Step {
	var out []review.Step
	if n, swapped := renames(p); n > 0 {
		st := review.Step{Phase: "rename", Action: plural(n, "file", "files")}
		if len(swapped) > 0 {
			st.Lines = []string{"through a temporary name: " + strings.Join(swapped, ", ")}
		}
		out = append(out, st)
	}
	if p.From == p.To {
		return out
	}
	st := review.Step{Phase: "move", Action: "album to " + p.To + "/"}
	var with []string
	for _, rel := range in.Album.Other {
		top, _, nested := strings.Cut(rel, "/")
		if nested {
			top += "/"
		}
		if !slices.Contains(with, top) {
			with = append(with, top)
		}
	}
	if len(with) > 0 && !in.Copy {
		st.Lines = append(st.Lines, "with: "+strings.Join(with, ", "))
	}
	for _, d := range p.Prune {
		st.Lines = append(st.Lines, "prune: "+d+"/ (if empty)")
	}
	return append(out, st)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
