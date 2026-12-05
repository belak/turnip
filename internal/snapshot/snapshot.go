// Package snapshot remembers the stat of directories' entries when a
// command last left them settled, so a command over the library can skip
// an album nothing has touched without opening its files. Snapshots are a
// cache: losing one costs reading the album again.
package snapshot

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/inspect"
)

// Entry is one directory entry's stat. The ctime and inode catch a write
// that put the old mtime back, as some taggers do.
type Entry struct {
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	ModTime    int64  `json:"mtime"`
	ChangeTime int64  `json:"ctime"`
	Inode      uint64 `json:"inode"`
}

// Snapshot is the stat of each of some directories' entries, in order.
type Snapshot [][]Entry

// Equal reports whether two snapshots hold the same stats.
func (s Snapshot) Equal(o Snapshot) bool {
	return slices.EqualFunc(s, o, func(a, b []Entry) bool { return slices.Equal(a, b) })
}

// Take stats each directory's entries, by name, leaving out turnip's
// staging. A directory that does not exist has none.
func Take(dirs ...string) (Snapshot, error) {
	out := make(Snapshot, len(dirs))
	for i, dir := range dirs {
		entries, err := entries(dir)
		if err != nil {
			return nil, err
		}
		out[i] = entries
	}
	return out, nil
}

func entries(dir string) ([]Entry, error) {
	des, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	var out []Entry
	for _, d := range des {
		if strings.HasPrefix(d.Name(), inspect.TempPrefix) {
			continue
		}
		info, err := d.Info()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		ctime, inode := changeTime(info)
		out = append(out, Entry{Name: d.Name(), Size: info.Size(), ModTime: info.ModTime().UnixNano(), ChangeTime: ctime, Inode: inode})
	}
	return out, nil
}

// Store keeps snapshots by album under one cache directory, for one set of
// settings: everything the plans depend on besides the files.
type Store struct {
	Cache    cache.Cache
	Dir      string
	Settings string
}

type entry struct {
	Settings string   `json:"settings"`
	Snapshot Snapshot `json:"snapshot"`
}

func (s Store) path(rel string) string {
	sum := sha256.Sum256([]byte(rel))
	return filepath.Join(s.Dir, hex.EncodeToString(sum[:])+".json")
}

// Get returns the snapshot of an album, reporting false when there is
// none for these settings.
func (s Store) Get(rel string) (Snapshot, bool, error) {
	var e entry
	ok, err := s.Cache.GetJSON(s.path(rel), &e)
	if err != nil || !ok || e.Settings != s.Settings {
		return nil, false, err
	}
	return e.Snapshot, true, nil
}

// Put records the snapshot of an album.
func (s Store) Put(rel string, snap Snapshot) error {
	return s.Cache.PutJSON(s.path(rel), entry{Settings: s.Settings, Snapshot: snap})
}
