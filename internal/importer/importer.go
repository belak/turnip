// Package importer brings albums into the library: it reads a rip, matches
// it to a MusicBrainz release or takes it as local, builds the change
// screen, and records it, copying a rip from outside the master through
// staging.
package importer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/match"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/scan"
)

// Importer imports albums into the master.
type Importer struct {
	Master   fsafe.Root
	DB       *db.DB
	MB       *mb.Client
	Planner  *fix.Planner
	Art      art.Policy
	Sidecars config.Sidecars
}

// Candidate is one rip being imported.
type Candidate struct {
	// Dir is the rip's absolute directory.
	Dir string
	// Rel is its path relative to the master root for an in-place import,
	// or "" for a copying one.
	Rel   string
	Files *inspect.Album
	// Audio holds each file's audio identity, aligned with Files.Files.
	Audio  []string
	Locals []match.Local
	// Other lists the rip's other files that are copied with it.
	Other []string

	// Release is the chosen release, nil while undecided or local.
	Release     *mb.Release
	ReleaseJSON []byte
	// Cached is set when the release came from the library's cache.
	Cached  bool
	Mapping match.Mapping
	Local   bool
	// Want, when set, holds each track's values as edited in review;
	// otherwise tracks take the release's values, or the rip's for local.
	Want []meta.Values
	// Plan is the change screen's plan once a release or local is chosen.
	Plan *fix.Plan
}

// InPlace reports whether the rip is already in the master.
func (c *Candidate) InPlace() bool { return c.Rel != "" }

// Decided reports whether a release or local has been chosen.
func (c *Candidate) Decided() bool { return c.Release != nil || c.Local }

// Skip is a directory that is not imported, and why.
type Skip struct {
	Dir    string
	Reason string
}

// Discover finds the albums at or under dir and reads them. Albums already
// in the library, and directories that are not one album, are skipped.
func (im *Importer) Discover(ctx context.Context, dir string) ([]*Candidate, []Skip, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, nil, err
	}
	if abs, err = filepath.EvalSymlinks(abs); err != nil {
		return nil, nil, err
	}
	res := scan.Walk(abs)
	if len(res.Errs) > 0 {
		return nil, nil, errors.Join(res.Errs...)
	}
	var out []*Candidate
	var skips []Skip
	if len(res.Albums) == 0 {
		skips = append(skips, Skip{abs, "no FLAC files"})
	}
	for _, sa := range res.Albums {
		if len(sa.Nested) > 0 {
			skips = append(skips, Skip{sa.Dir, fmt.Sprintf("audio in subdirectories (%s); an album is one directory",
				strings.Join(sa.Nested, ", "))})
			continue
		}
		c := &Candidate{Dir: sa.Dir}
		if rel, ok := im.Master.Rel(sa.Dir); ok {
			c.Rel = filepath.ToSlash(rel)
		}
		if why, err := im.imported(ctx, c); err != nil {
			return nil, nil, err
		} else if why != "" {
			skips = append(skips, Skip{sa.Dir, why})
			continue
		}
		if err := im.read(ctx, c, sa); err != nil {
			skips = append(skips, Skip{sa.Dir, err.Error()})
			continue
		}
		out = append(out, c)
	}
	return out, skips, nil
}

// imported reports why a rip is already in the library, or "".
func (im *Importer) imported(ctx context.Context, c *Candidate) (string, error) {
	if c.InPlace() {
		albums, err := im.DB.Q.ListAlbums(ctx)
		if err != nil {
			return "", err
		}
		for _, a := range albums {
			if a.Path == c.Rel {
				return "already in the library", nil
			}
		}
		return "", nil
	}
	src, err := im.DB.Q.GetImportSource(ctx, c.Dir)
	if err == nil {
		al, err := im.DB.Q.GetAlbum(ctx, src.AlbumID)
		if err != nil {
			return "", err
		}
		return "already imported, as " + al.Path, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	return "", nil
}

func (im *Importer) read(ctx context.Context, c *Candidate, sa scan.Album) error {
	c.Files = inspect.Read(sa)
	if len(c.Files.Errs) > 0 {
		return errors.Join(c.Files.Errs...)
	}
	for _, f := range c.Files.Files {
		id, err := flac.AudioIdentity(ctx, f.Path)
		if err != nil {
			return err
		}
		c.Audio = append(c.Audio, id)
		name := filepath.Base(f.Path)
		c.Locals = append(c.Locals, match.Local{
			Name: name, Tags: f.Tags, Length: f.Audio.Length, Hint: match.ParseHint(name, f.Tags),
		})
	}
	for _, rel := range sa.Other {
		rel = filepath.ToSlash(rel)
		if im.Sidecars.Enable && sidecar(im.Sidecars, rel) {
			c.Other = append(c.Other, rel)
		}
	}
	return nil
}

// TagReleaseID returns the release ID every file's tags agree on, or "".
func (c *Candidate) TagReleaseID() string {
	id := ""
	for _, f := range c.Files.Files {
		v := meta.TagValues(f.Tags, []string{"MUSICBRAINZ_ALBUMID"})
		if len(v) == 0 {
			return ""
		}
		if id != "" && v[0] != id {
			return ""
		}
		id = v[0]
	}
	if !mb.IsMBID(id) {
		return ""
	}
	return id
}

var releaseURL = regexp.MustCompile(`musicbrainz\.org/release/([0-9a-f-]{36})`)

// ParseReleaseID reads a release ID or a MusicBrainz release URL.
func ParseReleaseID(s string) (string, error) {
	s = strings.TrimSpace(s)
	if mb.IsMBID(s) {
		return s, nil
	}
	if m := releaseURL.FindStringSubmatch(s); m != nil && mb.IsMBID(m[1]) {
		return m[1], nil
	}
	if strings.Contains(s, "musicbrainz.org/release-group/") {
		return "", errors.New("release-group URLs are not supported yet; paste a release URL")
	}
	return "", fmt.Errorf("%q is not a MusicBrainz release ID or URL", s)
}

// ChooseRelease matches the rip to a release, from the library's cache or
// MusicBrainz. Every file must map to a track, and every track to a file.
func (im *Importer) ChooseRelease(ctx context.Context, c *Candidate, id string) error {
	r, data, cached, err := im.lookup(ctx, id)
	if err != nil {
		return err
	}
	m := match.Map(r, c.Locals)
	var problems []string
	for _, i := range m.Unmapped() {
		problems = append(problems, c.Locals[i].Name+" matches no track")
	}
	for _, ref := range m.Free(r) {
		problems = append(problems, fmt.Sprintf("track %d-%d %q has no file", ref.Disc, ref.Track.Position, ref.Track.Title))
	}
	if len(problems) > 0 {
		return &FitError{Release: r, Problems: problems}
	}
	c.Release, c.ReleaseJSON, c.Cached, c.Mapping, c.Local, c.Want = r, data, cached, m, false, nil
	return im.prepare(ctx, c)
}

// FitError is a release the rip does not fit.
type FitError struct {
	Release  *mb.Release
	Problems []string
}

func (e *FitError) Error() string {
	return fmt.Sprintf("%s does not fit: %s", e.Release.Title, strings.Join(e.Problems, "; "))
}

// ChooseLocal takes the rip without a release: every field comes from its
// tags, as overrides.
func (im *Importer) ChooseLocal(ctx context.Context, c *Candidate) error {
	c.Release, c.ReleaseJSON, c.Cached, c.Mapping, c.Local, c.Want = nil, nil, false, match.Mapping{}, true, nil
	return im.prepare(ctx, c)
}

// Album returns the album the candidate would record, not yet in the
// library: its Path is the rip's directory as the plan reads it.
func (c *Candidate) Album() *catalog.Album {
	a := &catalog.Album{Path: filepath.Base(c.Dir)}
	if c.InPlace() {
		a.Path = c.Rel
	}
	if c.Release != nil {
		a.ReleaseID, a.Release = c.Release.ID, c.Release
	}
	for i, f := range c.Files.Files {
		t := &catalog.Track{
			File: filepath.Base(f.Path), AudioID: c.Audio[i], Length: f.Audio.Length,
			SampleRate: f.Audio.SampleRate, BitDepth: f.Audio.BitDepth, Channels: f.Audio.Channels,
		}
		mbv, want := meta.Values{}, c.Files.Values[i]
		if c.Release != nil {
			t.ReleaseTrackID = c.Mapping.Tracks[i]
			mbv, _ = meta.FromRelease(c.Release, t.ReleaseTrackID)
			want = mbv
		}
		if c.Want != nil {
			want = c.Want[i]
		}
		t.Fields = catalog.Classify(mbv, want)
		a.Tracks = append(a.Tracks, t)
	}
	return a
}

// prepare chooses the cover and plans the change screen.
func (im *Importer) prepare(ctx context.Context, c *Candidate) error {
	a := c.Album()
	src := fix.Source{Label: c.Label(), Copied: c.Other}
	if !c.InPlace() {
		root, err := fsafe.NewRoot(filepath.Dir(c.Dir))
		if err != nil {
			return err
		}
		src.Root = root
	}
	cover, err := im.chooseCover(ctx, c)
	if err != nil {
		return err
	}
	src.Cover = cover
	c.Plan = im.Planner.PlanSource(ctx, a, src)
	if !c.InPlace() {
		im.resume(ctx, c)
	}
	if c.Release != nil {
		used, err := im.releaseUsed(ctx, c.Release.ID)
		if err != nil {
			return err
		}
		if used != "" {
			c.Plan.Errs = append(c.Plan.Errs, used)
		}
	}
	return nil
}

// resume lets an import continue whose copy was published before a crash:
// the destination then is an exact copy of this rip, and is not a
// collision. Any other directory there stays an error.
func (im *Importer) resume(ctx context.Context, c *Candidate) {
	exists := fmt.Sprintf("%s/ already exists", c.Plan.Dir)
	i := slices.Index(c.Plan.Errs, exists)
	if i < 0 {
		return
	}
	if err := im.checkEarlierCopy(ctx, c, c.Plan.Dir); err != nil {
		c.Plan.Errs[i] = err.Error()
		return
	}
	c.Plan.Errs = slices.Delete(c.Plan.Errs, i, i+1)
}

// Label names the rip on the change screen: its master-relative path in
// place, else its directory with the home directory shortened to ~.
func (c *Candidate) Label() string {
	if c.InPlace() {
		return c.Rel
	}
	if home, err := os.UserHomeDir(); err == nil {
		if rel, err := filepath.Rel(home, c.Dir); err == nil && !strings.HasPrefix(rel, "..") {
			return path.Join("~", filepath.ToSlash(rel))
		}
	}
	return c.Dir
}

// Commit records the album and, for a copying import, copies the rip into
// the master first. It returns the recorded album, which still needs a fix.
func (im *Importer) Commit(ctx context.Context, c *Candidate) (*catalog.Album, error) {
	if c.Plan == nil || len(c.Plan.Errs) > 0 {
		return nil, errors.New("the album has errors")
	}
	dir := c.Rel
	if !c.InPlace() {
		dir = c.Plan.Dir
		if err := im.copy(ctx, c, dir); err != nil {
			return nil, err
		}
	} else if c.Plan.Cover != nil {
		if err := im.writeCover(c.Dir, c.Plan.Cover); err != nil {
			return nil, err
		}
	}

	a := c.Album()
	var id int64
	err := im.DB.Tx(ctx, func(q *dbq.Queries) error {
		if c.Release != nil && !c.Cached {
			if err := q.PutRelease(ctx, dbq.PutReleaseParams{ID: c.Release.ID, Data: string(c.ReleaseJSON), FetchedAt: catalog.Now()}); err != nil {
				return fmt.Errorf("cache release: %w", err)
			}
		}
		na := catalog.NewAlbum{ReleaseID: a.ReleaseID, Path: dir}
		for _, t := range a.Tracks {
			na.Tracks = append(na.Tracks, catalog.NewTrack{
				File: t.File, ReleaseTrackID: t.ReleaseTrackID, AudioID: t.AudioID, Length: t.Length,
				SampleRate: t.SampleRate, BitDepth: t.BitDepth, Channels: t.Channels, Fields: t.Fields,
			})
		}
		var err error
		if id, err = catalog.AddAlbum(ctx, q, na); err != nil {
			return err
		}
		if !c.InPlace() {
			return q.PutImportSource(ctx, dbq.PutImportSourceParams{Path: c.Dir, AlbumID: id, ImportedAt: catalog.Now()})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return catalog.LoadAlbum(ctx, im.DB.Q, id)
}

// RemoveSource deletes a copied rip's files after a verified import, then
// the directories that leaves empty, up to the rip's directory itself.
// Files import did not copy are left, and reported.
func (im *Importer) RemoveSource(c *Candidate) ([]string, error) {
	if c.InPlace() {
		return nil, nil
	}
	for _, f := range c.Files.Files {
		if err := os.Remove(f.Path); err != nil {
			return nil, err
		}
	}
	for _, rel := range c.Other {
		if err := os.Remove(filepath.Join(c.Dir, filepath.FromSlash(rel))); err != nil {
			return nil, err
		}
	}
	var left []string
	err := filepath.WalkDir(c.Dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(c.Dir, p)
			left = append(left, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(left) == 0 {
		return nil, os.RemoveAll(c.Dir)
	}
	return left, nil
}

// Edit applies values edited in review. release is the document's release
// field: unchanged, "" for local (keeping every value), or another release
// to rematch, keeping the edited values that differ from the old one.
func (im *Importer) Edit(ctx context.Context, c *Candidate, release string, want []meta.Values) error {
	id := ""
	if release != "" {
		var err error
		if id, err = ParseReleaseID(release); err != nil {
			return err
		}
	}
	cur := c.Album()
	switch {
	case c.Release != nil && id == c.Release.ID, c.Release == nil && id == "":
	case id == "":
		if err := im.ChooseLocal(ctx, c); err != nil {
			return err
		}
	default:
		used, err := im.releaseUsed(ctx, id)
		if err != nil {
			return err
		}
		if used != "" {
			return errors.New(used)
		}
		if err := im.ChooseRelease(ctx, c, id); err != nil {
			return err
		}
		next := c.Album()
		for i, t := range cur.Tracks {
			want[i] = catalog.Rematch(cur.MB(t), next.MB(next.Tracks[i]), want[i])
		}
	}
	c.Want = want
	return im.prepare(ctx, c)
}
