package inspect

import (
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

// IntentFile is turnip.toml, which marks a directory as an album.
const IntentFile = "turnip.toml"

// Albums lists the album directories under root, relative to it with
// forward slashes: the directories holding audio and turnip.toml. Those
// holding audio without turnip.toml are untracked: turnip did not import
// or adopt them. Hidden directories, such as import's staging, are left
// out.
func Albums(root string) (albums, untracked []string, err error) {
	err = walk(root, func(dir string, names []string) {
		switch {
		case !slices.ContainsFunc(names, IsAudio):
		case slices.Contains(names, IntentFile):
			albums = append(albums, dir)
		default:
			untracked = append(untracked, dir)
		}
	})
	slices.Sort(albums)
	slices.Sort(untracked)
	return albums, untracked, err
}

// IsAlbum reports whether a directory's file names make it an album:
// audio and turnip.toml.
func IsAlbum(names []string) bool {
	return slices.ContainsFunc(names, IsAudio) && slices.Contains(names, IntentFile)
}

// Dirs walks root for the directories below it whose file names keep
// accepts, and returns them relative to root with forward slashes,
// sorted. Hidden directories are not walked.
func Dirs(root string, keep func(names []string) bool) ([]string, error) {
	var out []string
	err := walk(root, func(dir string, names []string) {
		if keep(names) {
			out = append(out, dir)
		}
	})
	slices.Sort(out)
	return out, err
}

// walk calls fn, in order, with each directory below root that holds
// files, relative to root with forward slashes, and all its files'
// names. Hidden directories are not walked.
func walk(root string, fn func(dir string, names []string)) error {
	byDir := map[string][]string{}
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
		rel := filepath.ToSlash(dir)
		byDir[rel] = append(byDir[rel], d.Name())
		return nil
	})
	if err != nil {
		return fmt.Errorf("read %s: %w", root, err)
	}
	for _, dir := range slices.Sorted(maps.Keys(byDir)) {
		fn(dir, byDir[dir])
	}
	return nil
}
