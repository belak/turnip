// Package importer is the copy flow around fix: it copies a rip into a
// staging directory under the root through verified copies, recognizes an
// album already imported, compares the plan made on the copy with the one
// approved on the source, and removes the source for --move.
package importer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/gain"
	"github.com/belak/turnip/internal/glob"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rename"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tag"
)

// StagingDir is the directory under the root that holds imports being
// copied.
const StagingDir = ".turnip-staging"

// Staging returns the staging directory for a source: named after it, with
// a hash of its path so two sources with one name do not collide.
func Staging(root, src string) string {
	sum := sha256.Sum256([]byte(src))
	return filepath.Join(root, StagingDir, filepath.Base(src)+"-"+hex.EncodeToString(sum[:8]))
}

// Under reports whether path is the root or inside it.
func Under(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Select splits a source album's files into those import copies (every
// audio file, turnip.toml, and the sidecars the filter takes) and those it
// leaves behind. The files art uses (art.Plan.Uses) are in neither: art
// writes the target's cover itself.
func Select(a *inspect.Album, s config.Import, artUses []string) (copied, left []string) {
	for _, f := range a.Files {
		copied = append(copied, f.Name)
	}
	for _, rel := range a.Other {
		switch {
		case slices.Contains(artUses, rel):
		case rel == intent.FileName:
			copied = append(copied, rel)
		case glob.Any(s.IncludeSidecars, rel) && !glob.Any(s.ExcludeSidecars, rel):
			copied = append(copied, rel)
		default:
			left = append(left, rel)
		}
	}
	return copied, left
}

// Copier copies a rip into staging.
type Copier struct {
	FLAC flac.Helper
	// Progress, when set, hears the copy step and each file.
	Progress retag.Progress
}

// Copy copies files of the album a (relative to its directory) into a
// fresh staging directory dst, replacing any left by an earlier run, and
// verifies each copy: content hashes for every file, and flac -t with the
// audio identity for audio.
func (c Copier) Copy(ctx context.Context, a *inspect.Album, files []string, dst string) error {
	if err := os.RemoveAll(dst); err != nil {
		return fmt.Errorf("remove leftover staging: %w", err)
	}
	ids := map[string]string{}
	for _, f := range a.Files {
		ids[f.Name] = f.AudioID
	}
	for _, g := range copyGroups(a, files) {
		if c.Progress != nil {
			c.Progress.Step("copy", g.detail, len(g.files))
		}
		for _, rel := range g.files {
			if ctx.Err() != nil {
				return retag.ErrInterrupted
			}
			if c.Progress != nil {
				c.Progress.Item(rel)
			}
			to := filepath.Join(dst, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
				return err
			}
			if err := fsafe.Copy(filepath.Join(a.Dir, filepath.FromSlash(rel)), to); err != nil {
				return err
			}
			if id, ok := ids[rel]; ok {
				if err := (inspect.Options{FLAC: c.FLAC}).Verify(ctx, to, id); err != nil {
					return fmt.Errorf("%s: copy failed verification: %w", rel, err)
				}
			}
		}
	}
	crash.Point(crash.ImportStaged)
	return nil
}

// copyGroup is the files one copy step takes, and how it names them.
type copyGroup struct {
	files  []string
	detail string
}

// copyGroups divides the files import copies into the album's tracks,
// named by count, and the other files, named by name: a copy step each.
func copyGroups(a *inspect.Album, files []string) []copyGroup {
	var tracks, other []string
	for _, rel := range files {
		if slices.ContainsFunc(a.Files, func(f inspect.File) bool { return f.Name == rel }) {
			tracks = append(tracks, rel)
		} else {
			other = append(other, rel)
		}
	}
	var out []copyGroup
	switch len(tracks) {
	case 0:
	case 1:
		out = append(out, copyGroup{tracks, "1 track"})
	default:
		out = append(out, copyGroup{tracks, fmt.Sprintf("%d tracks", len(tracks))})
	}
	if len(other) > 0 {
		out = append(out, copyGroup{other, strings.Join(other, ", ")})
	}
	return out
}

// Screen returns a fix screen made for an import of the album a at src,
// whichever directory the plan was made in: copy steps first name what
// goes, the tracks and then the other files, a warning names what the sidecar globs leave behind, and with
// removed (--move) a cleanup step follows the move.
func Screen(s review.Album, src string, a *inspect.Album, copied, left, removed []string) review.Album {
	s.From = src
	s.ListUnchanged = true
	var copies []review.Step
	for _, g := range copyGroups(a, copied) {
		copies = append(copies, review.Step{Phase: "copy", Action: g.detail})
	}
	if len(copies) > 0 {
		copies[0].Action += " from the rip"
	}
	if len(left) > 0 {
		s.Warnings = append(slices.Clone(s.Warnings), "skipped by import.*_sidecars: "+strings.Join(left, ", "))
	}
	s.Steps = slices.Concat(copies, s.Steps)
	if len(removed) > 0 {
		s.Steps = append(s.Steps, review.Step{Phase: "cleanup", Action: retag.Files(len(removed)) + " from the rip"})
	}
	return s
}

// RemoveStaging removes a staged copy, and the staging directory under
// root when that leaves it empty.
func RemoveStaging(root, staging string) error {
	if err := os.RemoveAll(staging); err != nil {
		return fmt.Errorf("remove staging: %w", err)
	}
	err := os.Remove(filepath.Join(root, StagingDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTEMPTY) && !errors.Is(err, syscall.EEXIST) {
		return fmt.Errorf("remove staging: %w", err)
	}
	return nil
}

// Existing reports whether target already holds the source's album, the
// "already imported" case: false when target does not exist or is the
// source itself, and an error when it holds other audio.
func Existing(ctx context.Context, target string, src *inspect.Album, h flac.Helper) (bool, error) {
	if target == src.Dir {
		return false, nil
	}
	exists, err := fsafe.Exists(target)
	if err != nil || !exists {
		return false, err
	}
	t, err := inspect.Read(ctx, target, inspect.Options{FLAC: h})
	if err != nil {
		return false, err
	}
	if !Imported(t, src) {
		return false, fmt.Errorf("%s/ already exists and holds other audio than %s/", target, src.Dir)
	}
	return true, nil
}

// TagTarget is where the album's own tags, with its turnip.toml's path
// overrides (intent.PathLayers, nil for none), would put it under root,
// "" when they render no path. import looks there for the album already
// imported before asking for a release.
func TagTarget(a *inspect.Album, overrides []meta.Layer, r *paths.Renderer, root string) string {
	exts := make([]string, len(a.Files))
	for i, f := range a.Files {
		exts[i] = strings.ToLower(filepath.Ext(f.Name))
	}
	p := r.Album(rename.PathValues(rename.FromTags(a), overrides), exts)
	if p.Dir == "" || len(p.Errs) > 0 {
		return ""
	}
	return filepath.Join(root, p.Dir)
}

// PlanCopy plans fix again on the staged copy a, as src was planned on
// the source: the same target, release, and turnip.toml text, matched to
// the copy's files. disk is the copy's turnip.toml as copied, nil when
// there is none. It returns the copy's tag input, for planning again
// after an edit, and its plan.
func PlanCopy(ctx context.Context, env fix.Env, a *inspect.Album, disk *intent.Intent, src tag.Input) (tag.Input, *fix.Plan, error) {
	in := src
	in.Album, in.Disk, in.Cur = a, disk, nil
	if src.Cur != nil {
		// The source's text, as on disk or edited, matched to the copy's
		// files.
		cur, err := intent.Parse(src.Cur.Text, intent.Files(a), src.Fields)
		if err != nil {
			return in, nil, err
		}
		in.Cur = cur
	}
	t, err := tag.Make(in)
	if err != nil {
		return in, nil, err
	}
	inputs, err := fix.Load(ctx, env, a, t)
	if err != nil {
		return in, nil, err
	}
	return in, fix.Make(t, inputs), nil
}

// Imported reports whether target holds the source's album: the same
// audio identities, as many of each.
func Imported(target, src *inspect.Album) bool {
	ids := func(a *inspect.Album) []string {
		out := make([]string, len(a.Files))
		for i, f := range a.Files {
			out[i] = f.AudioID
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(ids(target), ids(src))
}

// RemoveSource removes the copied files from src and the directories
// that leaves empty, src included.
func RemoveSource(src string, copied []string) error {
	dirs := map[string]bool{}
	for _, rel := range copied {
		path := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		for d := filepath.Dir(path); d != src && Under(src, d); d = filepath.Dir(d) {
			dirs[d] = true
		}
	}
	paths := make([]string, 0, len(dirs)+1)
	for d := range dirs {
		paths = append(paths, d)
	}
	// Deepest first, then src itself.
	slices.SortFunc(paths, func(a, b string) int { return len(b) - len(a) })
	paths = append(paths, src)
	for _, d := range paths {
		entries, err := os.ReadDir(d)
		if err != nil || len(entries) > 0 {
			continue
		}
		if err := os.Remove(d); err != nil {
			return err
		}
	}
	return nil
}

// Same reports whether two fix plans are the same whatever directory
// each was made in: the plan made on the copy against the one approved on
// the source. It compares whole values, so anything it does not set aside
// counts as a difference: the screen the user approved, without the
// directory, its move step, and the release line (which says whether
// the release was fetched), and what the screen only summarizes.
func Same(a, b *fix.Plan) bool {
	return reflect.DeepEqual(approved(a), approved(b))
}

// approval is a fix plan without what names its directory.
type approval struct {
	Screen  review.Album
	Intent  []byte
	Edits   []retag.Edit
	Moves   []rename.Move
	Measure []gain.Job
	Cover   *art.Image
	Remove  string
}

func approved(p *fix.Plan) approval {
	s := p.Screen
	s.From, s.Lines = "", nil
	// The move step names the directory the plan was made in, and what
	// travels with it; the moves and the target are compared on their own.
	s.Steps = slices.DeleteFunc(slices.Clone(s.Steps), func(st review.Step) bool { return st.Phase == "move" })
	edits := slices.Clone(p.Edits)
	for i := range edits {
		// The file's stat when read: a copy's differs.
		edits[i].Size, edits[i].ModTime = 0, 0
	}
	return approval{
		Screen: s, Intent: p.Tag.Intent, Edits: edits, Moves: p.Rename.Moves,
		Measure: p.Gain.Measure, Cover: p.Art.Cover, Remove: p.Art.Remove,
	}
}
