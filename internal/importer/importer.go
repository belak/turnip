// Package importer implements in-place import: it discovers uncatalogued
// album directories under the master root, proposes them as-is (no
// MusicBrainz match yet), and catalogs approved albums before making their
// files match desired state.
package importer

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/apply"
	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rsgain"
	"github.com/belak/turnip/internal/scan"
)

// editionSuffixRe finds a beets aunique suffix at the end of a directory
// name.
var editionSuffixRe = regexp.MustCompile(` \[[^\[\]]*\]$`)

// Sidecar dispositions.
const (
	DispCopy    = "sidecar"
	DispPair    = "paired"
	DispExclude = "excluded"
	DispOther   = "not a sidecar"
)

// Candidate is one discovered album directory and its proposal.
type Candidate struct {
	// Dir is the album directory relative to the master root.
	Dir   string
	Read  *inspect.Album
	Plan  *apply.Plan
	Album *catalog.Album
	// CoverSource names where the cover comes from: an image file, the
	// embedded art, or "" for none.
	CoverSource string
	// Left lists files left in place and not catalogued, with why.
	Left   []string
	Nested []string
	// Blockers that come from discovery rather than planning.
	Blockers []string
	// identities holds each track's audio identity, aligned with tracks.
	identities []string
	sidecars   []sidecar
}

type sidecar struct {
	name  string // relative to the album directory
	kind  string
	track int // paired track index, or -1
	hash  string
	size  int64
	mtime int64
}

// Blocked reports whether the album cannot be imported.
func (c *Candidate) Blocked() bool {
	return len(c.Blockers) > 0 || (c.Plan != nil && len(c.Plan.Blockers) > 0)
}

// AllBlockers lists every reason the album cannot be imported.
func (c *Candidate) AllBlockers() []string {
	out := slices.Clone(c.Blockers)
	if c.Plan != nil {
		out = append(out, c.Plan.Blockers...)
	}
	return out
}

// Importer discovers and imports albums in place.
type Importer struct {
	Root     fsafe.Root
	Policy   catalog.Policy
	Sidecars config.Sidecars
	// Catalog is every album already catalogued.
	Catalog []*catalog.Album
}

// Walk scans an absolute path inside the master root for album
// directories. It does not read tags.
func (im *Importer) Walk(path string) *scan.Result {
	return scan.Walk(path)
}

// Known returns the catalogued track paths.
func (im *Importer) Known() map[string]bool {
	known := map[string]bool{}
	for _, a := range im.Catalog {
		for _, t := range a.Tracks {
			known[t.Row.Path] = true
		}
	}
	return known
}

// Dirs returns the folded desired directory of every catalogued album,
// mapped to its current directory, for collision checks.
func (im *Importer) Dirs() map[string]string {
	out := map[string]string{}
	for _, a := range im.Catalog {
		if d := im.Policy.Desired(a); d.Paths.Dir != "" {
			out[paths.Fold(d.Paths.Dir)] = a.Dir()
		}
	}
	return out
}

// Candidate reads one scanned album directory and plans it. It returns nil
// when every track is already catalogued. others maps folded desired
// directories already claimed, by the catalog or earlier candidates in the
// run, to who claims them; the candidate's own directory is added.
func (im *Importer) Candidate(ctx context.Context, sa scan.Album, known map[string]bool, others map[string]string) *Candidate {
	rel, ok := im.Root.Rel(sa.Dir)
	if !ok {
		rel = "."
	}
	catalogued := 0
	for _, tr := range sa.Tracks {
		if r, _ := im.Root.Rel(tr.Path); known[r] {
			catalogued++
		}
	}
	switch {
	case catalogued == len(sa.Tracks):
		return nil
	case catalogued > 0:
		return &Candidate{Dir: rel, Blockers: []string{
			fmt.Sprintf("%d of %d tracks are already catalogued in another album", catalogued, len(sa.Tracks)),
		}}
	}

	c := im.candidate(ctx, sa, rel)
	if c.Plan != nil && c.Plan.Dir != "" {
		key := paths.Fold(c.Plan.Dir)
		apply.CheckCollisions([]*apply.Plan{c.Plan}, others)
		if _, taken := others[key]; !taken {
			others[key] = rel
		}
	}
	return c
}

func (im *Importer) candidate(ctx context.Context, sa scan.Album, rel string) *Candidate {
	c := &Candidate{Dir: rel}
	if rel == "." {
		c.Blockers = append(c.Blockers, "audio directly in the master root is not an album directory")
		return c
	}
	c.Read = inspect.Read(sa)
	for _, err := range c.Read.Errs {
		c.Blockers = append(c.Blockers, err.Error())
	}
	if len(c.Read.Files) == 0 {
		return c
	}

	a := &catalog.Album{Row: dbq.Album{ID: -1}}
	for i, f := range c.Read.Files {
		trackRel, _ := im.Root.Rel(f.Path)
		info, err := os.Stat(f.Path)
		if err != nil {
			c.Blockers = append(c.Blockers, err.Error())
			return c
		}
		id, err := flac.AudioIdentity(ctx, f.Path)
		if err != nil {
			c.Blockers = append(c.Blockers, err.Error())
			return c
		}
		c.identities = append(c.identities, id)
		artHash := ""
		if f.Front != nil {
			artHash = fsafe.HashBytes(f.Front)
		}
		encoded := catalog.EncodeTags(f.Tags)
		a.Tracks = append(a.Tracks, &catalog.Track{
			Row: dbq.Track{
				ID: int64(-1 - i), Position: int64(i + 1), Path: trackRel, AudioMd5: id,
				AppliedTags: encoded, AppliedArt: artHash,
				ObservedSize: info.Size(), ObservedMtime: info.ModTime().UnixNano(),
				ObservedTags: encoded, ObservedArt: artHash, ObservedAudio: id,
			},
			Import: snapshot(c.Read, i),
		})
	}
	c.Album = a

	// An existing beets aunique suffix becomes the edition suffix.
	plain := im.Policy.Desired(a)
	if plain.Paths.Dir != "" && filepath.Base(plain.Paths.Dir) != filepath.Base(rel) {
		if cand := editionSuffixRe.FindString(filepath.Base(rel)); cand != "" {
			a.Edition = cand
			if withSuffix := im.Policy.Desired(a); filepath.Base(withSuffix.Paths.Dir) != filepath.Base(rel) {
				a.Edition = ""
			}
		}
	}

	im.classify(c, sa, a)
	c.Plan = (&apply.Planner{Root: im.Root, Policy: im.Policy}).Plan(ctx, a, nil)
	return c
}

// snapshot returns a track's import snapshot from a read album.
func snapshot(r *inspect.Album, i int) meta.TrackTags {
	return meta.TrackTags{Tags: r.Files[i].Tags, Disc: r.Discs[i]}
}

// classify picks the cover and sorts the other files into sidecars and
// files left in place.
func (im *Importer) classify(c *Candidate, sa scan.Album, a *catalog.Album) {
	var cands []art.Candidate
	for _, name := range sa.Other {
		if !art.IsImageName(name) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(sa.Dir, name))
		if err != nil {
			continue
		}
		info, err := art.Inspect(data)
		if err != nil {
			continue
		}
		cands = append(cands, art.Candidate{Name: name, Width: info.Width, Height: info.Height})
	}

	coverName := ""
	if chosen, ok := im.Policy.Art.Choose(cands); ok {
		coverName = chosen.Name
		c.CoverSource = chosen.Name
		if s, ok := im.sidecarFor(sa.Dir, chosen.Name, catalog.Cover, -1); ok {
			a.Assets = append(a.Assets, im.assetRow(c, a, s))
		}
	} else if front := firstFront(c.Read); front != nil {
		if content, format, err := im.Policy.Art.Master(front); err == nil {
			rel := catalog.CoverPath(c.Dir, format)
			a.PendingCover = &catalog.PendingCover{Path: rel, Data: content}
			c.CoverSource = "embedded art"
			if abs, err := im.Root.Abs(rel); err != nil {
				c.Blockers = append(c.Blockers, err.Error())
			} else if exists, _ := fsafe.Exists(abs); exists {
				c.Blockers = append(c.Blockers, "cannot extract the embedded cover: "+rel+" exists")
			}
		}
	}

	stems := map[string]int{}
	for i, f := range c.Read.Files {
		stems[strings.TrimSuffix(f.Path, filepath.Ext(f.Path))] = i
	}
	for _, name := range sa.Other {
		if name == coverName {
			continue
		}
		disp := im.disposition(name)
		switch disp {
		case DispPair:
			abs := filepath.Join(sa.Dir, name)
			if i, ok := stems[strings.TrimSuffix(abs, filepath.Ext(abs))]; ok {
				if s, ok := im.sidecarFor(sa.Dir, name, catalog.Paired, i); ok {
					a.Assets = append(a.Assets, im.assetRow(c, a, s))
				}
				continue
			}
			fallthrough
		case DispCopy:
			if s, ok := im.sidecarFor(sa.Dir, name, catalog.Sidecar, -1); ok {
				a.Assets = append(a.Assets, im.assetRow(c, a, s))
			}
		default:
			c.Left = append(c.Left, fmt.Sprintf("%s (%s)", name, disp))
		}
	}
}

func firstFront(r *inspect.Album) []byte {
	for _, f := range r.Files {
		if f.Front != nil {
			return f.Front
		}
	}
	return nil
}

func (im *Importer) sidecarFor(dir, name, kind string, track int) (sidecar, bool) {
	abs := filepath.Join(dir, name)
	info, err := os.Lstat(abs)
	if err != nil || !info.Mode().IsRegular() {
		return sidecar{}, false
	}
	hash, _, err := fsafe.Hash(abs)
	if err != nil {
		return sidecar{}, false
	}
	return sidecar{name: name, kind: kind, track: track, hash: hash, size: info.Size(), mtime: info.ModTime().UnixNano()}, true
}

// assetRow records a sidecar on the candidate and returns its planning row.
func (im *Importer) assetRow(c *Candidate, a *catalog.Album, s sidecar) dbq.Asset {
	c.sidecars = append(c.sidecars, s)
	row := dbq.Asset{
		ID: int64(-1 - len(c.sidecars)), Kind: s.kind, Name: s.name, Path: filepath.Join(c.Dir, s.name),
		Hash: s.hash, ObservedSize: s.size, ObservedMtime: s.mtime,
	}
	if s.track >= 0 {
		row.TrackID = sql.NullInt64{Int64: a.Tracks[s.track].Row.ID, Valid: true}
	}
	return row
}

// disposition classifies a non-audio file by the sidecar patterns, matched
// case-insensitively against its name. Exclusions win over pairing, and
// pairing over copying.
func (im *Importer) disposition(name string) string {
	base := strings.ToLower(filepath.Base(name))
	match := func(patterns []string) bool {
		for _, p := range patterns {
			if ok, _ := filepath.Match(strings.ToLower(p), base); ok {
				return true
			}
		}
		return false
	}
	switch {
	case match(im.Sidecars.Exclude):
		return DispExclude
	case match(im.Sidecars.Pair):
		return DispPair
	case match(im.Sidecars.Copy):
		return DispCopy
	default:
		return DispOther
	}
}

// Import catalogs an approved candidate, then makes its files match
// desired state. Analysis is measured first so it commits with the
// catalog. Cancelling ctx after the commit leaves the album catalogued and
// partly out of date, for reconcile to finish.
func (im *Importer) Import(ctx context.Context, d *db.DB, ex *apply.Executor, c *Candidate) error {
	if c.Blocked() {
		return fmt.Errorf("%s is blocked", c.Dir)
	}
	work := context.WithoutCancel(ctx)

	var results []rsgain.Result
	if im.Policy.ReplayGain {
		files := make([]string, len(c.Album.Tracks))
		for i, t := range c.Album.Tracks {
			files[i] = filepath.Join(im.Root.Path, t.Row.Path)
		}
		var err error
		if results, err = rsgain.Measure(ctx, files); err != nil {
			return err
		}
	}
	if ctx.Err() != nil {
		return apply.ErrInterrupted
	}

	coverPath, coverHash := "", ""
	var coverSize, coverMtime int64
	if pc := c.Album.PendingCover; pc != nil {
		var err error
		if coverSize, coverMtime, err = im.writeCover(pc); err != nil {
			return err
		}
		coverPath, coverHash = pc.Path, fsafe.HashBytes(pc.Data)
	}

	id, err := im.commit(work, d, c, results, coverPath, coverHash, coverSize, coverMtime)
	if err != nil {
		return err
	}
	crash.Point(crash.ImportCommitted)

	q := d.Q
	album, err := catalog.LoadAlbum(work, q, id)
	if err != nil {
		return err
	}
	plan := (&apply.Planner{Root: im.Root, Policy: im.Policy}).Plan(work, album, nil)
	if err := apply.RecordObservations(work, q, plan); err != nil {
		return err
	}
	if len(plan.Blockers) > 0 || len(plan.Conflicts()) > 0 {
		return fmt.Errorf("%s changed after review; run turnip reconcile to finish it", c.Dir)
	}
	return ex.Apply(ctx, plan)
}

// writeCover publishes an extracted cover through staging. It never
// replaces an existing file.
func (im *Importer) writeCover(pc *catalog.PendingCover) (int64, int64, error) {
	abs, err := im.Root.Abs(pc.Path)
	if err != nil {
		return 0, 0, err
	}
	if exists, err := fsafe.Exists(abs); err != nil || exists {
		return 0, 0, fmt.Errorf("cannot extract the embedded cover: %s exists", pc.Path)
	}
	stage, err := im.Root.Stage()
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	staged := filepath.Join(stage, filepath.Base(abs))
	if err := fsafe.WriteFile(staged, pc.Data); err != nil {
		return 0, 0, err
	}
	if h, _, err := fsafe.Hash(staged); err != nil || h != fsafe.HashBytes(pc.Data) {
		return 0, 0, fmt.Errorf("%s: staged cover failed verification", pc.Path)
	}
	if err := fsafe.Publish(staged, abs); err != nil {
		return 0, 0, fmt.Errorf("publish cover: %w", err)
	}
	crash.Point(crash.CoverCreated)
	info, err := os.Stat(abs)
	if err != nil {
		return 0, 0, err
	}
	return info.Size(), info.ModTime().UnixNano(), nil
}

func (im *Importer) commit(ctx context.Context, d *db.DB, c *Candidate, results []rsgain.Result,
	coverPath, coverHash string, coverSize, coverMtime int64,
) (int64, error) {
	now := catalog.Now()
	var albumID int64
	err := d.Tx(ctx, func(q *dbq.Queries) error {
		var err error
		albumID, err = q.InsertAlbum(ctx, dbq.InsertAlbumParams{AddedAt: now})
		if err != nil {
			return fmt.Errorf("record album: %w", err)
		}
		ids := make([]int64, len(c.Album.Tracks))
		for i, t := range c.Album.Tracks {
			r := t.Row
			ids[i], err = q.InsertTrack(ctx, dbq.InsertTrackParams{
				AlbumID: albumID, Position: r.Position, Path: r.Path, AudioMd5: r.AudioMd5,
				AppliedTags: r.AppliedTags, AppliedArt: r.AppliedArt,
				ObservedSize: r.ObservedSize, ObservedMtime: r.ObservedMtime,
				ObservedTags: r.ObservedTags, ObservedArt: r.ObservedArt, ObservedAudio: r.ObservedAudio, ObservedAt: now,
			})
			if err != nil {
				return fmt.Errorf("record %s: %w", r.Path, err)
			}
			if err := q.InsertImportTags(ctx, dbq.InsertImportTagsParams{
				TrackID: ids[i], Tags: catalog.EncodeTags(t.Import.Tags), DirDisc: int64(t.Import.Disc), ReadAt: now,
			}); err != nil {
				return fmt.Errorf("record import tags: %w", err)
			}
			if results != nil {
				res := results[i]
				if err := q.SetAnalysis(ctx, dbq.SetAnalysisParams{
					TrackID: ids[i], SettingsKey: rsgain.SettingsKey,
					TrackGain: res.TrackGain, TrackPeak: res.TrackPeak,
					AlbumGain: res.AlbumGain, AlbumPeak: res.AlbumPeak, MeasuredAt: now,
				}); err != nil {
					return fmt.Errorf("record analysis: %w", err)
				}
			}
		}
		for _, s := range c.sidecars {
			params := dbq.InsertAssetParams{
				AlbumID: albumID, Kind: s.kind, Name: s.name, Path: filepath.Join(c.Dir, s.name),
				Hash: s.hash, ObservedSize: s.size, ObservedMtime: s.mtime, ObservedAt: now,
			}
			if s.track >= 0 {
				params.TrackID = sql.NullInt64{Int64: ids[s.track], Valid: true}
			}
			if _, err := q.InsertAsset(ctx, params); err != nil {
				return fmt.Errorf("record %s: %w", s.name, err)
			}
		}
		if coverPath != "" {
			if _, err := q.InsertAsset(ctx, dbq.InsertAssetParams{
				AlbumID: albumID, Kind: catalog.Cover, Name: filepath.Base(coverPath), Path: coverPath,
				Hash: coverHash, ObservedSize: coverSize, ObservedMtime: coverMtime, ObservedAt: now,
			}); err != nil {
				return fmt.Errorf("record cover: %w", err)
			}
		}
		if c.Album.Edition != "" {
			if err := q.SetEditionSuffix(ctx, dbq.SetEditionSuffixParams{AlbumID: albumID, Suffix: c.Album.Edition}); err != nil {
				return fmt.Errorf("record edition suffix: %w", err)
			}
		}
		return nil
	})
	return albumID, err
}
