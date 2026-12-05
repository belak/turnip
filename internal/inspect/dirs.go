package inspect

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

// Albums lists the album directories under root, relative to it with
// forward slashes: every directory below it holding FLAC files. Hidden
// directories, such as import's staging, are left out.
func Albums(root string) ([]string, error) {
	return Dirs(root, func(names []string) bool { return slices.ContainsFunc(names, IsAudio) })
}

// Dirs walks root for the directories below it whose file names keep
// accepts, and returns them relative to root with forward slashes,
// sorted. Hidden directories are not walked.
func Dirs(root string, keep func(names []string) bool) ([]string, error) {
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
