// Package rename is the rename stage: it plans how an album's audio files
// and its directory are renamed to the path templates under the root.
// Planning is pure. It needs a few facts about the filesystem (what
// exists along the target path, which files are links to one another),
// which Needs lists and Gather reads; Apply carries a plan out.
package rename

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/review"
)

// AsidePrefix starts the temporary name a file takes to break a cycle of
// renames. The rest is a hash of its final name, so the next run can
// finish an interrupted swap.
const AsidePrefix = ".turnip-swap-"

// Aside returns the temporary name for a file whose final name is name.
func Aside(name string) string {
	sum := sha256.Sum256([]byte(name))
	return AsidePrefix + hex.EncodeToString(sum[:8]) + ".flac"
}

// Input is everything a rename plan depends on.
type Input struct {
	Album *inspect.Album
	// Values are each file's fields with derived fields set, aligned with
	// the album's files: from the tags (FromTags) when rename runs alone,
	// or tag's planned fields inside fix.
	Values []meta.Values
	// Root is the absolute, symlink-free root the album moves under.
	Root  string
	Paths *paths.Renderer
	// Facts are what Gather read for Needs.
	Facts Facts
	// Copy is set when the album is copied under the root before it
	// moves, as import does: its own filesystem and parents do not matter.
	Copy bool
	// Intent is the album's turnip.toml, nil when it has none. Its table
	// headings follow the renames.
	Intent []byte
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
	// Unlink lists extra names of files that are links to another file in
	// the album, left by an interrupted rename, to remove first.
	Unlink []string
	// Prune lists the directories under the root, nearest first, to
	// remove if the move leaves them empty.
	Prune []string
	// Names holds each file's final name, aligned with the album's files.
	Names []string
	// Intent is turnip.toml with its table headings following the
	// renames, written before any file moves; nil when it does not change.
	Intent []byte
	Errors []string
	Screen review.Album
}

// Changes reports whether applying the plan changes anything.
func (p *Plan) Changes() bool {
	return p.From != p.To || len(p.Moves) > 0 || len(p.Unlink) > 0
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

// render renders each file's target, relative to the root.
func render(in Input) *paths.AlbumPaths {
	return in.Paths.Album(in.Values, ".flac")
}

// Needs lists the facts Make needs: each file, the album directory and the
// root, and every directory along the target path.
func Needs(in Input) Need {
	n := Need{Stat: []string{in.Album.Dir, in.Root}}
	for _, f := range in.Album.Files {
		n.Stat = append(n.Stat, in.Album.Path(f))
	}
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

	links := linked(in, a)
	var kept []meta.Values
	var index []int
	for i, v := range in.Values {
		if !links[i] {
			kept, index = append(kept, v), append(index, i)
		}
	}
	r := in.Paths.Album(kept, ".flac")
	for k, err := range r.TrackErrs {
		if err != nil {
			fail("%s: %v", a.Files[index[k]].Name, err)
		}
	}
	for _, err := range r.Errs {
		fail("%v", err)
	}
	for i, f := range a.Files {
		p.Names[i] = f.Name
	}
	for k, rel := range r.Tracks {
		if rel != "" {
			p.Names[index[k]] = filepath.Base(rel)
		}
	}
	for i := range a.Files {
		if links[i] {
			p.Unlink = append(p.Unlink, a.Files[i].Name)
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
		p.To, p.Moves, p.Unlink, p.Prune = p.From, nil, nil, nil
	}
	if len(p.Errors) == 0 && in.Intent != nil {
		rekeyIntent(in, p)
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

// rekeyIntent points turnip.toml's table headings at the files' new
// names: the comment that names a file, and a key qualified by one.
func rekeyIntent(in Input, p *Plan) {
	var e intent.Edits
	for i, f := range in.Album.Files {
		to := p.Names[i]
		if to == f.Name || slices.Contains(p.Unlink, f.Name) {
			continue
		}
		e.Rekey = append(e.Rekey,
			intent.Rekey{Old: f.AudioID, New: f.AudioID, OldName: f.Name, NewName: to},
			intent.Rekey{Old: f.AudioID + ":" + f.Name, New: f.AudioID + ":" + to, OldName: f.Name, NewName: to})
	}
	if e.Empty() {
		return
	}
	if text := intent.Edit(in.Intent, e); !bytes.Equal(text, in.Intent) {
		p.Intent = text
	}
}

// linked marks the files that are a second name for another file in the
// album, as an interrupted no-clobber rename leaves them: of each group of
// names for one file, the one already at its target is kept, else the
// first.
func linked(in Input, a *inspect.Album) map[int]bool {
	st := in.Facts.Stat
	byFile := map[[2]uint64][]int{}
	for i, f := range a.Files {
		s := st[a.Path(f)]
		if s.Ino != 0 {
			key := [2]uint64{s.Dev, s.Ino}
			byFile[key] = append(byFile[key], i)
		}
	}
	out := map[int]bool{}
	for _, group := range byFile {
		if len(group) < 2 {
			continue
		}
		keep := group[0]
		if target, err := in.Paths.Track(in.Values[group[0]], ".flac"); err == nil {
			for _, i := range group {
				if a.Files[i].Name == filepath.Base(target) {
					keep = i
				}
			}
		}
		for _, i := range group {
			if i != keep {
				out[i] = true
			}
		}
	}
	return out
}

// planMoves orders the file renames: a file moves once its new name is
// free, and a cycle is broken by moving one file aside first.
func planMoves(in Input, p *Plan, fail func(string, ...any)) {
	a := in.Album

	skip := map[int]bool{}
	for _, name := range p.Unlink {
		for i, f := range a.Files {
			if f.Name == name {
				skip[i] = true
			}
		}
	}

	type pending struct{ from, to string }
	var todo []pending
	targets := map[string]string{}
	for i, f := range a.Files {
		if skip[i] {
			continue
		}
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
	s := review.Album{Files: len(a.Files), From: p.From, To: p.To, Errors: p.Errors}
	if len(in.Values) > 0 {
		v := in.Values[0]
		s.Header = strings.Join(slices.DeleteFunc([]string{v.Get("album"), v.Get("albumartist")}, func(x string) bool { return x == "" }), " · ")
	}
	order := make([]int, len(a.Files))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(x, y int) int {
		vx, vy := in.Values[x], in.Values[y]
		return cmp.Or(cmp.Compare(vx.Int("disc"), vy.Int("disc")), cmp.Compare(vx.Int("number"), vy.Int("number")),
			cmp.Compare(p.Names[x], p.Names[y]))
	})
	for _, i := range order {
		f, v := a.Files[i], in.Values[i]
		pos := "-"
		if v.Has("number") {
			pos = strconv.Itoa(v.Int("number"))
			if v.Int("discs") > 1 {
				pos = strconv.Itoa(v.Int("disc")) + "-" + pos
			}
		}
		t := review.Track{Pos: pos, From: f.Name, To: p.Names[i], Length: f.Audio.Length}
		if slices.Contains(p.Unlink, f.Name) {
			t.To = f.Name
			s.Notes = append(s.Notes, f.Name+" is a second name for another file in the album; it is removed")
		}
		s.Tracks = append(s.Tracks, t)
	}
	if p.Intent != nil {
		s.Notes = append(s.Notes, intent.FileName+": its table headings follow the new names")
	}
	for _, m := range p.Moves {
		if strings.HasPrefix(m.To, AsidePrefix) {
			s.Notes = append(s.Notes, m.From+" moves aside to "+m.To+" first, to free its name")
		}
	}
	p.Screen = s
}
