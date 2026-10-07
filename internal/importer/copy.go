package importer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/belak/turnip/internal/apply"
	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rsgain"
	"github.com/belak/turnip/internal/scan"
	"github.com/belak/turnip/internal/tags"
)

// CopyPlan is a copying import's proposal: where each source file goes in
// the master and what is written there.
type CopyPlan struct {
	Desired *catalog.Desired
	// Dir is the desired album directory, root-relative.
	Dir      string
	Tracks   []*CopyTrack
	Cover    *CopyAsset
	Sidecars []*CopyAsset
	// Embed is the embedded front cover, nil for none.
	Embed     []byte
	EmbedHash string
	Measure   bool
	Blockers  []string
	Notes     []string
}

// CopyTrack is one audio file copied into the master.
type CopyTrack struct {
	Track *catalog.Track
	// Src is the absolute source path; To the root-relative destination.
	Src, To string
	// Tags are the desired tags, without gain until measured.
	Tags map[string][]string
	// Changes are the tags that differ from the source file's.
	Changes []apply.FieldDiff
	// file is the index of the source file.
	file int
}

// CopyAsset is a cover or sidecar copied into the master.
type CopyAsset struct {
	Kind string
	// Name is the sidecar's path relative to the album directory.
	Name string
	// Src is the absolute source path, "" for a cover extracted from
	// embedded art.
	Src string
	To  string
	// Data is the cover content after the art policy.
	Data []byte
	// Hash is the recorded content hash of the source.
	Hash  string
	asset dbq.Asset
}

// CopyCandidate reads an album directory outside the master for a
// copying import.
func (im *Importer) CopyCandidate(ctx context.Context, sa scan.Album) *Candidate {
	c := &Candidate{Dir: sa.Dir, Source: sa.Dir}
	im.read(ctx, c, sa, func(path string) string {
		r, err := filepath.Rel(sa.Dir, path)
		if err != nil {
			return path
		}
		return r
	})
	return c
}

// planCopy proposes a copying import of the candidate's current choice.
func (im *Importer) planCopy(ctx context.Context, c *Candidate, others map[string]string) {
	a := c.Album
	d := im.Policy.Desired(a)
	p := &CopyPlan{Desired: d, Dir: d.Paths.Dir, Measure: im.Policy.ReplayGain}
	c.Copy, c.Plan = p, nil
	block := func(format string, args ...any) { p.Blockers = append(p.Blockers, fmt.Sprintf(format, args...)) }

	for _, err := range d.PinErrs {
		block("%v", err)
	}
	names := make([]string, len(a.Tracks))
	for i, t := range a.Tracks {
		names[i] = t.Row.Path
	}
	p.Blockers = append(p.Blockers, apply.Required(d.Meta, names)...)
	for i, err := range d.Paths.TrackErrs {
		if err != nil {
			block("track %d path: %v", i+1, err)
		}
	}
	for _, err := range d.Paths.Errs {
		block("path: %v", err)
	}

	im.planCopyCover(c, p)
	for i, t := range a.Tracks {
		fi := fileIndex(t.Row.ID)
		ct := &CopyTrack{Track: t, Src: c.Read.Files[fi].Path, To: d.Paths.Tracks[i], Tags: d.Tags[i], file: fi}
		for _, tag := range catalog.TagDiff(t.Import.Tags, ct.Tags) {
			ct.Changes = append(ct.Changes, apply.FieldDiff{Tag: tag, Observed: t.Import.Tags[tag], Desired: ct.Tags[tag]})
		}
		p.Tracks = append(p.Tracks, ct)
	}
	for _, as := range a.Assets {
		if as.Kind == catalog.Cover {
			continue
		}
		ca := &CopyAsset{Kind: as.Kind, Name: as.Name, Src: as.Path, Hash: as.Hash, asset: as}
		ca.To = a.AssetPath(as, p.Dir, d.Paths.Tracks)
		p.Sidecars = append(p.Sidecars, ca)
	}
	im.checkCopyCues(c, p)
	if p.Dir == "" {
		return
	}

	key := paths.Fold(p.Dir)
	if other, ok := others[key]; ok {
		block("%s collides with the album at %s; an edition suffix is needed", p.Dir, other)
	} else {
		others[key] = c.Dir
		c.claim = key
	}
	if len(p.Blockers) == 0 {
		p.Blockers = append(p.Blockers, im.copyDestinations(p)...)
	}
}

func (im *Importer) planCopyCover(c *Candidate, p *CopyPlan) {
	var data []byte
	ca := &CopyAsset{Kind: catalog.Cover}
	if cover := c.Album.Cover(); cover != nil {
		ca.Name, ca.Src, ca.Hash = cover.Name, cover.Path, cover.Hash
		var err error
		if data, err = os.ReadFile(cover.Path); err != nil {
			p.Blockers = append(p.Blockers, fmt.Sprintf("cover %s: %v", cover.Name, err))
			return
		}
	} else if pc := c.Album.PendingCover; pc != nil {
		data = pc.Data
		ca.Name = "embedded art"
	} else {
		return
	}
	content, format, err := im.Policy.Art.Master(data)
	if err != nil {
		p.Blockers = append(p.Blockers, fmt.Sprintf("cover %s: %v", ca.Name, err))
		return
	}
	embed, err := im.Policy.Art.Embedded(content)
	if err != nil {
		p.Blockers = append(p.Blockers, fmt.Sprintf("cover %s: %v", ca.Name, err))
		return
	}
	ca.Data, ca.To = content, catalog.CoverPath(p.Dir, format)
	p.Cover, p.Embed, p.EmbedHash = ca, embed, fsafe.HashBytes(embed)
}

// checkCopyCues reports cue sheets whose FILE references will not match
// the copied tracks' names.
func (im *Importer) checkCopyCues(c *Candidate, p *CopyPlan) {
	desired, current := map[string]bool{}, map[string]bool{}
	for _, t := range p.Tracks {
		desired[t.To] = true
		if rel, err := filepath.Rel(c.Source, t.Src); err == nil {
			current[filepath.Join(p.Dir, rel)] = true
		}
	}
	for _, s := range p.Sidecars {
		if !strings.EqualFold(filepath.Ext(s.Name), ".cue") {
			continue
		}
		data, err := os.ReadFile(s.Src)
		if err != nil {
			continue
		}
		for _, ref := range apply.CueFiles(data) {
			if note := apply.CueNote(s.Name, ref, s.To, s.To, desired, current); note != "" {
				p.Notes = append(p.Notes, note)
			}
		}
	}
}

// dests lists every destination of the plan.
func (p *CopyPlan) dests() []string {
	var out []string
	for _, t := range p.Tracks {
		out = append(out, t.To)
	}
	if p.Cover != nil {
		out = append(out, p.Cover.To)
	}
	for _, s := range p.Sidecars {
		out = append(out, s.To)
	}
	return out
}

// copyDestinations applies the destination rules to a copying import: the
// album directory must not exist or be empty, no symlink may lie on the
// way, every file lands inside it, no two land on the same folded name,
// and no component of the directory folds to the name of a different
// existing entry.
func (im *Importer) copyDestinations(p *CopyPlan) []string {
	var out []string
	abs, err := im.Root.Abs(p.Dir)
	if err != nil {
		return []string{err.Error()}
	}
	info, err := os.Lstat(abs)
	switch {
	case err == nil && !info.IsDir():
		out = append(out, "destination exists and is not a directory: "+p.Dir)
	case err == nil:
		entries, err := os.ReadDir(abs)
		if err != nil {
			out = append(out, err.Error())
		} else if len(entries) > 0 {
			out = append(out, fmt.Sprintf("destination directory holds other files: %s", filepath.Join(p.Dir, entries[0].Name())))
		}
	case !errors.Is(err, os.ErrNotExist):
		out = append(out, err.Error())
	}

	parent := "."
	for _, part := range strings.Split(p.Dir, string(filepath.Separator)) {
		entries, _ := os.ReadDir(filepath.Join(im.Root.Path, parent))
		for _, e := range entries {
			if e.Name() != part && paths.Fold(e.Name()) == paths.Fold(part) {
				out = append(out, fmt.Sprintf("destination %s collides with existing %s", p.Dir, filepath.Join(parent, e.Name())))
			}
		}
		parent = filepath.Join(parent, part)
	}

	seen := map[string]string{}
	for _, to := range p.dests() {
		if filepath.Dir(to) != p.Dir && !strings.HasPrefix(to, p.Dir+string(filepath.Separator)) {
			out = append(out, fmt.Sprintf("%s is outside the album directory %s", to, p.Dir))
		}
		if err := fsafe.CheckRel(to); err != nil {
			out = append(out, err.Error())
		}
		key := paths.Fold(to)
		if prev, ok := seen[key]; ok {
			out = append(out, fmt.Sprintf("%s and %s land on the same name", prev, to))
		}
		seen[key] = to
	}
	return out
}

// recheckSources rereads every source file and refuses an album whose
// files changed since review.
func (im *Importer) recheckSources(ctx context.Context, c *Candidate) error {
	p := c.Copy
	for _, t := range p.Tracks {
		info, err := os.Lstat(t.Src)
		if err != nil {
			return err
		}
		f, err := tags.Read(t.Src)
		if err != nil {
			return err
		}
		id, err := flac.AudioIdentity(ctx, t.Src)
		if err != nil {
			return err
		}
		artHash := ""
		if f.Front != nil {
			artHash = fsafe.HashBytes(f.Front)
		}
		r := t.Track.Row
		if !info.Mode().IsRegular() || info.Size() != r.ObservedSize || info.ModTime().UnixNano() != r.ObservedMtime ||
			id != r.AudioMd5 || artHash != r.ObservedArt || !catalog.SameTags(f.Tags, t.Track.Import.Tags) {
			return fmt.Errorf("%s: %w", t.Src, ErrChanged)
		}
	}
	assets := p.Sidecars
	if p.Cover != nil && p.Cover.Src != "" {
		assets = append([]*CopyAsset{p.Cover}, assets...)
	}
	for _, s := range assets {
		hash, _, err := fsafe.Hash(s.Src)
		if err != nil {
			return err
		}
		if hash != s.Hash {
			return fmt.Errorf("%s: %w", s.Src, ErrChanged)
		}
	}
	return nil
}

// importCopy builds an approved copying import in staging, verifies it,
// publishes it with one directory rename, and then catalogs it with its
// source record. The source is only read. A crash before the rename
// leaves only staging; after it, an uncatalogued album that an in-place
// import takes in.
func (im *Importer) importCopy(ctx context.Context, d *db.DB, c *Candidate) error {
	p := c.Copy
	if err := im.recheckSources(ctx, c); err != nil {
		return err
	}
	if blockers := im.copyDestinations(p); len(blockers) > 0 {
		return fmt.Errorf("destination changed since the proposal: %s", blockers[0])
	}

	stage, err := im.Root.Stage()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	built := filepath.Join(stage, "album")
	staged := func(to string) string {
		rel, _ := filepath.Rel(p.Dir, to)
		return filepath.Join(built, rel)
	}
	if err := os.Mkdir(built, 0o755); err != nil {
		return err
	}

	for _, t := range p.Tracks {
		if ctx.Err() != nil {
			return apply.ErrInterrupted
		}
		if err := fsafe.Copy(t.Src, staged(t.To)); err != nil {
			return err
		}
	}

	var results []rsgain.Result
	if p.Measure {
		files := make([]string, len(p.Tracks))
		for i, t := range p.Tracks {
			files[i] = staged(t.To)
		}
		if results, err = rsgain.Measure(ctx, files); err != nil {
			if ctx.Err() != nil {
				return apply.ErrInterrupted
			}
			return err
		}
	}

	written := make([]dbq.Track, len(p.Tracks))
	for i, t := range p.Tracks {
		if ctx.Err() != nil {
			return apply.ErrInterrupted
		}
		want := t.Tags
		if results != nil {
			want = catalog.WithAnalysis(want, results[i])
		}
		path := staged(t.To)
		if err := tags.Write(path, want, p.Embed, c.Read.Files[t.file].FrontIndex); err != nil {
			return err
		}
		if err := flac.Verify(ctx, path, t.Track.Row.AudioMd5); err != nil {
			return fmt.Errorf("%s: staged file failed verification: %w", t.To, err)
		}
		back, err := tags.Read(path)
		if err != nil {
			return err
		}
		backArt := ""
		if back.Front != nil {
			backArt = fsafe.HashBytes(back.Front)
		}
		if !catalog.SameTags(back.Tags, want) || backArt != p.EmbedHash {
			return fmt.Errorf("%s: staged file failed verification: tags read back differ in %v", t.To, catalog.TagDiff(back.Tags, want))
		}
		r := t.Track.Row
		r.Path, r.AppliedTags, r.AppliedArt = t.To, catalog.EncodeTags(want), p.EmbedHash
		r.ObservedTags, r.ObservedArt, r.ObservedAudio = catalog.EncodeTags(back.Tags), backArt, r.AudioMd5
		written[i] = r
	}

	var assets []dbq.Asset
	var cover *assetRecord
	if p.Cover != nil {
		path := staged(p.Cover.To)
		if err := fsafe.WriteFile(path, p.Cover.Data); err != nil {
			return err
		}
		if h, _, err := fsafe.Hash(path); err != nil || h != fsafe.HashBytes(p.Cover.Data) {
			return fmt.Errorf("%s: staged cover failed verification", p.Cover.To)
		}
		if _, err := art.Inspect(p.Cover.Data); err != nil {
			return fmt.Errorf("%s: %w", p.Cover.To, err)
		}
		cover = &assetRecord{path: p.Cover.To, hash: fsafe.HashBytes(p.Cover.Data), embed: p.EmbedHash}
	}
	for _, s := range p.Sidecars {
		path := staged(s.To)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := fsafe.Copy(s.Src, path); err != nil {
			return err
		}
		if h, _, err := fsafe.Hash(path); err != nil || h != s.Hash {
			return fmt.Errorf("%s: %w", s.Src, ErrChanged)
		}
		row := s.asset
		row.Path = s.To
		assets = append(assets, row)
	}
	crash.Point(crash.ImportStaged)
	if ctx.Err() != nil {
		return apply.ErrInterrupted
	}

	if err := im.Root.MkdirAll(filepath.Dir(p.Dir)); err != nil {
		return err
	}
	if blockers := im.copyDestinations(p); len(blockers) > 0 {
		return fmt.Errorf("destination changed since the proposal: %s", blockers[0])
	}
	dest, err := im.Root.Abs(p.Dir)
	if err != nil {
		return err
	}
	if err := fsafe.PublishDir(built, dest); err != nil {
		return fmt.Errorf("publish %s: %w", p.Dir, err)
	}
	crash.Point(crash.ImportPublished)

	// Published: record it whatever happens to ctx now.
	work := context.WithoutCancel(ctx)
	stat := func(rel string) (int64, int64, error) {
		info, err := os.Lstat(filepath.Join(im.Root.Path, rel))
		if err != nil {
			return 0, 0, err
		}
		return info.Size(), info.ModTime().UnixNano(), nil
	}
	for i := range written {
		if written[i].ObservedSize, written[i].ObservedMtime, err = stat(written[i].Path); err != nil {
			return err
		}
	}
	for i := range assets {
		if assets[i].ObservedSize, assets[i].ObservedMtime, err = stat(assets[i].Path); err != nil {
			return err
		}
	}
	if cover != nil {
		if cover.size, cover.mtime, err = stat(cover.path); err != nil {
			return err
		}
	}
	if _, err := im.commit(work, d, c, results, cover, written, nonNil(assets)); err != nil {
		return err
	}
	crash.Point(crash.ImportCommitted)
	return nil
}

func nonNil(a []dbq.Asset) []dbq.Asset {
	if a == nil {
		return []dbq.Asset{}
	}
	return a
}
