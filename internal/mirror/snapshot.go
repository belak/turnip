package mirror

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/inspect"
)

// snapshotVersion is part of every snapshot's settings: changing how a
// mirror is planned bumps it, so every album is planned again.
const snapshotVersion = 1

// Entry is one directory entry's stat as a snapshot keeps it. The ctime
// and inode catch a write that put the old mtime back, as some taggers do.
type Entry struct {
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	ModTime    int64  `json:"mtime"`
	ChangeTime int64  `json:"ctime"`
	Inode      uint64 `json:"inode"`
}

// snapshot is one album's cache entry: the stat of the library album's
// and the mirror directory's entries when the two were last in sync.
type snapshot struct {
	Settings string  `json:"settings"`
	Source   []Entry `json:"source"`
	Mirror   []Entry `json:"mirror"`
}

// Snapshots remember, per album, the stat of every entry in the library
// album and its mirror directory when the two were last in sync, so a
// sync skips an album nothing has touched without opening its files. They
// are a cache: losing one costs reading the album again.
type Snapshots struct {
	Cache    cache.Cache
	Settings Settings
	Library  string
}

// path is an album's cache entry, under one directory per mirror.
func (s Snapshots) path(rel string) string {
	return filepath.Join("mirror", Hash([]byte(s.Settings.Name + "\n" + s.Settings.Root))[:16], Hash([]byte(rel))+".json")
}

// settings is everything a plan depends on besides the files.
func (s Snapshots) settings() string {
	st := s.Settings
	return strings.Join([]string{
		strconv.Itoa(snapshotVersion), s.Library, st.Root, st.Encoder(), st.Art,
		strconv.Itoa(st.ArtMax), strconv.Itoa(st.Quality),
	}, "\n")
}

// Check takes the stat of an album's entries and reports whether they are
// as the snapshot has them. The source stat is for Save once the album is
// in sync; it is taken before the album is read, so a change while it is
// read is seen next time.
func (s Snapshots) Check(rel string) (source []Entry, fresh bool, err error) {
	if source, err = entries(filepath.Join(s.Library, filepath.FromSlash(rel))); err != nil {
		return nil, false, err
	}
	if s.Settings.Reencode {
		return source, false, nil
	}
	var snap snapshot
	ok, err := s.Cache.GetJSON(s.path(rel), &snap)
	if err != nil || !ok || snap.Settings != s.settings() || !slices.Equal(snap.Source, source) {
		return source, false, nil
	}
	mirror, err := entries(filepath.Join(s.Settings.Root, filepath.FromSlash(rel)))
	if err != nil {
		return source, false, nil
	}
	return source, slices.Equal(snap.Mirror, mirror), nil
}

// Save records an album as in sync: the source stat Check took, and the
// mirror directory's now.
func (s Snapshots) Save(rel string, source []Entry) error {
	mirror, err := entries(filepath.Join(s.Settings.Root, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	return s.Cache.PutJSON(s.path(rel), snapshot{Settings: s.settings(), Source: source, Mirror: mirror})
}

// entries stats a directory's entries, by name, leaving out turnip's
// staging. A directory that does not exist has none.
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
