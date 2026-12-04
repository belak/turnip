// Package importer is the copy flow around fix: it copies a rip into a
// staging directory under the root through verified copies, recognizes an
// album already imported, compares the plan made on the copy with the one
// approved on the source, and removes the source for --move.
package importer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/glob"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/retag"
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
// audio file, turnip.toml, the cover files, and the sidecars the filter
// takes) and those it leaves behind.
func Select(a *inspect.Album, s config.Sidecars) (copied, left []string) {
	for _, f := range a.Files {
		copied = append(copied, f.Name)
	}
	for _, rel := range a.Other {
		switch {
		case rel == intent.FileName, art.IsCoverFile(rel):
			copied = append(copied, rel)
		case glob.Any(s.Include, rel) && !glob.Any(s.Exclude, rel):
			copied = append(copied, rel)
		default:
			left = append(left, rel)
		}
	}
	return copied, left
}

// Copy copies files (relative to src) into a fresh staging directory dst,
// replacing any left by an earlier run, and verifies each copy: content
// hashes for every file, and flac -t with the audio identity for audio.
func Copy(ctx context.Context, src, dst string, files []string, a *inspect.Album, h flac.Helper) error {
	if err := os.RemoveAll(dst); err != nil {
		return fmt.Errorf("remove leftover staging: %w", err)
	}
	ids := map[string]string{}
	for _, f := range a.Files {
		ids[f.Name] = f.AudioID
	}
	for _, rel := range files {
		if ctx.Err() != nil {
			return retag.ErrInterrupted
		}
		to := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := fsafe.Copy(filepath.Join(src, filepath.FromSlash(rel)), to); err != nil {
			return err
		}
		if id, ok := ids[rel]; ok {
			if err := h.Verify(ctx, to, id); err != nil {
				return fmt.Errorf("%s: copy failed verification: %w", rel, err)
			}
		}
	}
	crash.Point(crash.ImportStaged)
	return nil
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

// Same reports whether two fix plans apply the same changes, whatever
// directory each was made in: the plan made on the copy against the one
// approved on the source.
func Same(a, b *fix.Plan) bool {
	if !bytes.Equal(a.Tag.Intent, b.Tag.Intent) || a.Rename.To != b.Rename.To ||
		!slices.Equal(a.Rename.Names, b.Rename.Names) || !slices.Equal(a.Rename.Moves, b.Rename.Moves) ||
		a.Gain.Summary != b.Gain.Summary || a.Art.Summary != b.Art.Summary ||
		len(a.Errors) != len(b.Errors) {
		return false
	}
	if (a.Art.Cover == nil) != (b.Art.Cover == nil) ||
		(a.Art.Cover != nil && (a.Art.Cover.Name != b.Art.Cover.Name || !bytes.Equal(a.Art.Cover.Data, b.Art.Cover.Data))) {
		return false
	}
	return sameEdits(a.Edits, b.Edits)
}

func sameEdits(a, b []retag.Edit) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Name != y.Name || x.AudioID != y.AudioID {
			return false
		}
		cx, cy := x.Change, y.Change
		if !sameMap(cx.Text, cy.Text) || !sameMap(cx.Gain, cy.Gain) || cx.Pictures != cy.Pictures ||
			(cx.Front == nil) != (cy.Front == nil) || (cx.Front != nil && !bytes.Equal(cx.Front.Data, cy.Front.Data)) {
			return false
		}
	}
	return true
}

func sameMap(a, b map[string][]string) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !slices.Equal(v, b[k]) {
			return false
		}
	}
	return true
}
