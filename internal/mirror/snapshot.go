package mirror

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/snapshot"
)

// snapshotVersion is part of every snapshot's settings: changing how a
// mirror is planned bumps it, so every album is planned again.
const snapshotVersion = 1

// Snapshots remember, per album, the stat of every entry in the library
// album and its mirror directory when the two were last in sync, so a
// sync skips an album nothing has touched without opening its files.
type Snapshots struct {
	Cache    cache.Cache
	Settings Settings
	Library  string
}

// store keeps one directory of snapshots per mirror, for everything a
// plan depends on besides the files.
func (s Snapshots) store() snapshot.Store {
	st := s.Settings
	return snapshot.Store{
		Cache: s.Cache,
		Dir:   filepath.Join("mirror", Hash([]byte(st.Name + "\n" + st.Root))[:16]),
		Settings: strings.Join([]string{
			strconv.Itoa(snapshotVersion), s.Library, st.Root, st.Encoder(), st.Art,
			strconv.Itoa(st.ArtMax), strconv.Itoa(st.Quality),
		}, "\n"),
	}
}

// Check takes the stat of an album's entries and reports whether they are
// as the snapshot has them. The source stat is for Save once the album is
// in sync; it is taken before the album is read, so a change while it is
// read is seen next time.
func (s Snapshots) Check(rel string) (source []snapshot.Entry, fresh bool, err error) {
	now, err := snapshot.Take(filepath.Join(s.Library, filepath.FromSlash(rel)))
	if err != nil {
		return nil, false, err
	}
	source = now[0]
	if s.Settings.Reencode {
		return source, false, nil
	}
	old, ok, err := s.store().Get(rel)
	if err != nil || !ok || len(old) != 2 || !(snapshot.Snapshot{old[0]}).Equal(now) {
		return source, false, nil
	}
	mirror, err := snapshot.Take(filepath.Join(s.Settings.Root, filepath.FromSlash(rel)))
	if err != nil {
		return source, false, nil
	}
	return source, (snapshot.Snapshot{old[1]}).Equal(mirror), nil
}

// Save records an album as in sync: the source stat Check took, and the
// mirror directory's now.
func (s Snapshots) Save(rel string, source []snapshot.Entry) error {
	mirror, err := snapshot.Take(filepath.Join(s.Settings.Root, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	return s.store().Put(rel, snapshot.Snapshot{source, mirror[0]})
}
