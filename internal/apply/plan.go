// Package apply makes master files match desired state: it observes an
// album's files, plans retags, renames, and art changes, and executes them
// under the file safety rules, recording each operation as it completes so
// an interrupted run rolls forward.
package apply

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
)

// ArtTag names the embedded front cover in field differences.
const ArtTag = "(front cover)"

// Planner plans albums against one root.
type Planner struct {
	Root   fsafe.Root
	Policy catalog.Policy
	// Fresh rereads every file instead of trusting unchanged stats.
	Fresh bool
}

// Plan is the work needed to make one album's files match desired state.
type Plan struct {
	Album   *catalog.Album
	Desired *catalog.Desired
	// Dir is the desired album directory.
	Dir      string
	Tracks   []*TrackPlan
	Cover    *AssetPlan
	Sidecars []*AssetPlan
	// Embed is the desired embedded front cover, nil for none.
	Embed     []byte
	EmbedHash string
	// Measure is set when the album needs ReplayGain analysis first.
	Measure bool
	// Blockers skip the album; each names the reason.
	Blockers []string
	// Notes are informational lines for the proposal.
	Notes []string
}

// TrackPlan is one track's work.
type TrackPlan struct {
	Track *catalog.Track
	Obs   TrackObs
	// From is where the file is now; To is its desired path.
	From, To string
	Tags     map[string][]string
	// Retag rewrites the file's tags and art.
	Retag bool
	// Record marks a file that already matches desired state but whose
	// applied state is out of date, as after a crash before recording.
	Record bool
	// Conflict lists outside edits: observed differs from both the last
	// applied values and desired.
	Conflict []FieldDiff
	// Changes lists what Retag changes, for the proposal.
	Changes []FieldDiff
}

// Move reports whether the track changes path.
func (t *TrackPlan) Move() bool { return t.From != t.To }

// FieldDiff is one tag that differs.
type FieldDiff struct {
	Tag string
	// Field is the registry field holding the tag, or "" for a tag outside
	// the registry.
	Field    string
	Scope    meta.Scope
	Pinnable bool
	Applied  []string
	Observed []string
	Desired  []string
}

// AssetPlan is one asset's work.
type AssetPlan struct {
	Plan     *Plan
	Kind     string
	ID       int64
	Name     string
	Obs      AssetObs
	From, To string
	// Data is the new content when Rewrite is set.
	Data    []byte
	Rewrite bool
	// Accept records content that changed outside Turnip as the asset.
	Accept bool
	// Drop removes a missing sidecar from the catalog.
	Drop bool
}

// Move reports whether the asset changes path.
func (a *AssetPlan) Move() bool { return !a.Drop && a.From != a.To }

// Conflicts returns the tracks with outside edits.
func (p *Plan) Conflicts() []*TrackPlan {
	var out []*TrackPlan
	for _, t := range p.Tracks {
		if t.Conflict != nil {
			out = append(out, t)
		}
	}
	return out
}

// HasWork reports whether applying the plan changes any file or catalog
// fact a user would see. Recording already-matching files does not count.
func (p *Plan) HasWork() bool {
	if p.Measure {
		return true
	}
	for _, t := range p.Tracks {
		if t.Retag || t.Move() || t.Conflict != nil {
			return true
		}
	}
	for _, a := range p.assets() {
		if a.Rewrite || a.Move() || a.Drop {
			return true
		}
	}
	return false
}

// NeedsRecord reports whether the plan only has catalog bookkeeping.
func (p *Plan) NeedsRecord() bool {
	for _, t := range p.Tracks {
		if t.Record {
			return true
		}
	}
	for _, a := range p.assets() {
		if a.Drop {
			continue
		}
		row := assetRow(p.Album, a.ID)
		if a.Accept || row == nil || row.Path != a.From || (a.Kind == catalog.Cover && row.EmbedHash != p.EmbedHash) {
			return true
		}
	}
	return false
}

func (p *Plan) assets() []*AssetPlan {
	var out []*AssetPlan
	if p.Cover != nil {
		out = append(out, p.Cover)
	}
	return append(out, p.Sidecars...)
}

func (p *Plan) block(format string, args ...any) {
	p.Blockers = append(p.Blockers, fmt.Sprintf(format, args...))
}

// Plan observes an album's files and works out what to change. overwrite
// accepts the current observed state of every track as the baseline, as
// after the user chose Overwrite for its conflicts.
func (pl *Planner) Plan(ctx context.Context, a *catalog.Album, overwrite bool) *Plan {
	d := pl.Policy.Desired(a)
	p := &Plan{Album: a, Desired: d, Dir: d.Paths.Dir, Measure: d.NeedsAnalysis}
	for _, err := range d.PinErrs {
		p.block("%v", err)
	}
	for i, err := range d.Paths.TrackErrs {
		if err != nil {
			p.block("track %d path: %v", i+1, err)
		}
	}
	for _, err := range d.Paths.Errs {
		p.block("path: %v", err)
	}

	pl.planCover(p)
	pl.planTracks(ctx, p, overwrite)
	pl.planSidecars(p)
	if len(p.Blockers) == 0 {
		pl.checkDestinations(p)
	}
	return p
}

func (pl *Planner) planCover(p *Plan) {
	asset := p.Album.Cover()
	if asset == nil {
		if pc := p.Album.PendingCover; pc != nil {
			pl.planPendingCover(p, pc)
		}
		return
	}
	ap := &AssetPlan{Plan: p, Kind: catalog.Cover, ID: asset.ID, Name: asset.Name, From: asset.Path}
	p.Cover = ap

	obs, err := ObserveAsset(pl.Root, *asset, asset.Path, true)
	if err != nil {
		p.block("cover %s: %v", asset.Path, err)
		return
	}
	ap.Obs = obs
	if obs.Missing {
		found := pl.findMovedCover(*asset, p.Dir)
		if found == nil {
			p.block("cover missing: %s; restore it", asset.Path)
			return
		}
		obs = *found
		ap.From = found.Path
		p.Notes = append(p.Notes, fmt.Sprintf("cover found at %s", found.Path))
	}
	ap.Obs = obs
	if obs.Hash != asset.Hash {
		ap.Accept = true
		p.Notes = append(p.Notes, fmt.Sprintf("cover %s changed outside Turnip; using it", ap.From))
	}

	content, format, err := pl.Policy.Art.Master(obs.Data)
	if err != nil {
		p.block("cover %s: %v", ap.From, err)
		return
	}
	if string(content) != string(obs.Data) {
		ap.Rewrite = true
		ap.Data = content
	}
	ap.To = catalog.CoverPath(p.Dir, format)
	embed, err := pl.Policy.Art.Embedded(content)
	if err != nil {
		p.block("cover %s: %v", ap.From, err)
		return
	}
	p.Embed = embed
	p.EmbedHash = fsafe.HashBytes(embed)
}

// planPendingCover plans a cover an import extracts from embedded art. It
// is written at its pending path before the catalog commit, then moved
// with the album.
func (pl *Planner) planPendingCover(p *Plan, pc *catalog.PendingCover) {
	info, err := art.Inspect(pc.Data)
	if err != nil {
		p.block("embedded cover: %v", err)
		return
	}
	p.Cover = &AssetPlan{
		Plan: p, Kind: catalog.Cover, From: pc.Path, To: catalog.CoverPath(p.Dir, info.Format),
		Obs: AssetObs{Path: pc.Path, Hash: fsafe.HashBytes(pc.Data), Data: pc.Data},
	}
	embed, err := pl.Policy.Art.Embedded(pc.Data)
	if err != nil {
		p.block("embedded cover: %v", err)
		return
	}
	p.Embed, p.EmbedHash = embed, fsafe.HashBytes(embed)
}

// findMovedCover finds a cover that was moved but not recorded: a file at
// one of the desired cover paths with the recorded content.
func (pl *Planner) findMovedCover(asset dbq.Asset, dir string) *AssetObs {
	for _, format := range []string{"jpeg", "png"} {
		rel := catalog.CoverPath(dir, format)
		if rel == asset.Path {
			continue
		}
		obs, err := ObserveAsset(pl.Root, asset, rel, true)
		if err == nil && !obs.Missing && obs.Hash == asset.Hash {
			return &obs
		}
	}
	return nil
}

func (pl *Planner) planTracks(ctx context.Context, p *Plan, overwrite bool) {
	for i, t := range p.Album.Tracks {
		tp := &TrackPlan{Track: t, From: t.Row.Path, To: p.Desired.Paths.Tracks[i], Tags: p.Desired.Tags[i]}
		p.Tracks = append(p.Tracks, tp)

		obs, err := ObserveTrack(pl.Root, t, t.Row.Path, pl.Fresh)
		if err != nil {
			p.block("%s: %v", t.Row.Path, err)
			continue
		}
		tp.Obs = obs
		if obs.Missing {
			moved, err := FindMoved(ctx, pl.Root, t, tp.To)
			if err != nil || !moved {
				p.block("missing master file: %s", t.Row.Path)
				continue
			}
			tp.From = tp.To
			obs, err = ReadTrack(pl.Root, t, tp.To)
			if err != nil {
				p.block("%s: %v", tp.To, err)
				continue
			}
			p.Notes = append(p.Notes, fmt.Sprintf("track found at %s", tp.To))
		}
		tp.Obs = obs
		if obs.AudioMismatch {
			p.block("%s: audio differs from the catalog (file replaced outside Turnip)", tp.From)
			continue
		}
		if tp.To == "" {
			continue
		}

		applied, err := catalog.DecodeTags(t.Row.AppliedTags)
		if err != nil {
			p.block("%s: %v", tp.From, err)
			continue
		}
		matchesApplied := obs.Art == t.Row.AppliedArt && catalog.SameTags(obs.Tags, applied)
		if overwrite {
			matchesApplied = true
		}
		matchesDesired := !p.Measure && obs.Art == p.EmbedHash && catalog.SameTags(obs.Tags, tp.Tags)

		switch {
		case matchesDesired:
			if t.Row.AppliedArt != p.EmbedHash || !catalog.SameTags(applied, tp.Tags) || tp.From != t.Row.Path {
				tp.Record = true
			}
		case matchesApplied:
			tp.Retag = true
		default:
			// Outside edits that already agree with desired state are not
			// conflicts.
			if c := conflictDiff(obs, applied, tp.Tags, t.Row.AppliedArt, p.EmbedHash, p.Measure); len(c) > 0 {
				tp.Conflict = c
			} else {
				tp.Retag = true
			}
		}
		if tp.Retag {
			tp.Changes = diff(obs, tp.Tags, p.EmbedHash)
		}
	}
}

func (pl *Planner) planSidecars(p *Plan) {
	for _, asset := range p.Album.Assets {
		if asset.Kind == catalog.Cover {
			continue
		}
		ap := &AssetPlan{Plan: p, Kind: asset.Kind, ID: asset.ID, Name: asset.Name, From: asset.Path}
		ap.To = p.Album.AssetPath(asset, p.Dir, p.Desired.Paths.Tracks)
		p.Sidecars = append(p.Sidecars, ap)

		obs, err := ObserveAsset(pl.Root, asset, asset.Path, false)
		if err != nil {
			p.block("%s: %v", asset.Path, err)
			continue
		}
		if obs.Missing && ap.To != asset.Path {
			if moved, err := ObserveAsset(pl.Root, asset, ap.To, false); err == nil && !moved.Missing && moved.Hash == asset.Hash {
				obs = moved
				ap.From = ap.To
			}
		}
		ap.Obs = obs
		if obs.Missing {
			ap.Drop = true
			p.Notes = append(p.Notes, fmt.Sprintf("sidecar missing, dropped from the catalog: %s", asset.Path))
			continue
		}
		ap.Obs = obs
		if obs.Hash != asset.Hash {
			ap.Accept = true
			p.Notes = append(p.Notes, fmt.Sprintf("sidecar %s changed outside Turnip; keeping it", ap.From))
		}
	}
}

// diff lists the tags a retag changes: from the observed file to desired.
func diff(obs TrackObs, desired map[string][]string, desiredArt string) []FieldDiff {
	var out []FieldDiff
	for _, tag := range catalog.TagDiff(obs.Tags, desired) {
		out = append(out, fieldDiff(tag, nil, obs.Tags[tag], desired[tag]))
	}
	if obs.Art != desiredArt {
		out = append(out, FieldDiff{Tag: ArtTag, Field: "cover", Scope: meta.AlbumScope,
			Observed: artValue(obs.Art), Desired: artValue(desiredArt)})
	}
	return out
}

// conflictDiff lists the tags edited outside Turnip: observed differs from
// the last applied value. With analysis pending, gain tags are compared
// only with the applied values.
func conflictDiff(obs TrackObs, applied, desired map[string][]string, appliedArt, desiredArt string, measuring bool) []FieldDiff {
	var out []FieldDiff
	for _, tag := range catalog.TagDiff(obs.Tags, applied) {
		gain := strings.HasPrefix(tag, "REPLAYGAIN_")
		if slices.Equal(obs.Tags[tag], desired[tag]) && (!measuring || !gain) {
			continue
		}
		out = append(out, fieldDiff(tag, applied[tag], obs.Tags[tag], desired[tag]))
	}
	if obs.Art != appliedArt && obs.Art != desiredArt {
		out = append(out, FieldDiff{Tag: ArtTag, Field: "cover", Scope: meta.AlbumScope,
			Applied: artValue(appliedArt), Observed: artValue(obs.Art), Desired: artValue(desiredArt)})
	}
	return out
}

func fieldDiff(tag string, applied, observed, desired []string) FieldDiff {
	fd := FieldDiff{Tag: tag, Applied: applied, Observed: observed, Desired: desired}
	if f, ok := meta.FieldForTag(tag); ok {
		fd.Field = f.Name
		fd.Scope = f.Scope
		fd.Pinnable = f.Editable && !f.Derived
	}
	return fd
}

func artValue(hash string) []string {
	if hash == "" {
		return nil
	}
	return []string{"image " + hash[:12]}
}

// checkDestinations applies the no-clobber and destination directory rules
// to every move.
func (pl *Planner) checkDestinations(p *Plan) {
	own := map[string]bool{}
	for _, t := range p.Tracks {
		own[paths.Fold(t.From)] = true
	}
	for _, a := range p.assets() {
		own[paths.Fold(a.From)] = true
	}

	check := func(from, to string) {
		if from == to || to == "" {
			return
		}
		abs, err := pl.Root.Abs(to)
		if err != nil {
			p.block("%v", err)
			return
		}
		exists, err := fsafe.Exists(abs)
		if err != nil {
			p.block("%s: %v", to, err)
			return
		}
		if !exists {
			return
		}
		if same, _ := sameFile(pl.Root, from, to); same {
			return
		}
		if own[paths.Fold(to)] {
			return
		}
		p.block("destination exists and is not this album's: %s", to)
	}
	for _, t := range p.Tracks {
		check(t.From, t.To)
	}
	for _, a := range p.assets() {
		if a.Move() {
			check(a.From, a.To)
		}
	}

	current := p.Album.Dir()
	if p.Dir == "" || paths.Fold(p.Dir) == paths.Fold(current) {
		return
	}
	pl.checkDestDir(p, own)
	pl.checkSiblingCase(p, current)
}

// checkDestDir applies the destination directory rule: an existing
// destination album directory may hold only this album's files.
func (pl *Planner) checkDestDir(p *Plan, own map[string]bool) {
	abs, err := pl.Root.Abs(p.Dir)
	if err != nil {
		p.block("%v", err)
		return
	}
	err = filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && path == abs {
				return filepath.SkipAll
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := pl.Root.Rel(path)
		if !own[paths.Fold(rel)] {
			return fmt.Errorf("destination directory holds other files: %s", rel)
		}
		return nil
	})
	if err != nil {
		p.block("%v", err)
	}
}

// checkSiblingCase refuses a destination directory whose name differs only
// in case from an existing sibling that is not the album's own directory.
func (pl *Planner) checkSiblingCase(p *Plan, current string) {
	parent, base := filepath.Dir(p.Dir), filepath.Base(p.Dir)
	absParent, err := pl.Root.Abs(parent)
	if parent == "." {
		absParent, err = pl.Root.Path, nil
	}
	if err != nil {
		return
	}
	entries, err := os.ReadDir(absParent)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if name == base || paths.Fold(name) != paths.Fold(base) {
			continue
		}
		if filepath.Join(parent, name) == current || strings.HasPrefix(current, filepath.Join(parent, name)+string(filepath.Separator)) {
			continue
		}
		p.block("destination %s collides with existing %s", p.Dir, filepath.Join(parent, name))
	}
}

func sameFile(root fsafe.Root, a, b string) (bool, error) {
	ia, err := os.Lstat(filepath.Join(root.Path, a))
	if err != nil {
		return false, err
	}
	ib, err := os.Lstat(filepath.Join(root.Path, b))
	if err != nil {
		return false, err
	}
	return os.SameFile(ia, ib), nil
}

// CheckCollisions blocks albums whose desired directories collide, after
// case folding, with another album's. Collisions need an edition suffix,
// which v1 does not allocate yet.
func CheckCollisions(plans []*Plan, others map[string]string) {
	byKey := map[string][]*Plan{}
	for _, p := range plans {
		if p.Dir != "" {
			key := paths.Fold(p.Dir)
			byKey[key] = append(byKey[key], p)
		}
	}
	for _, p := range plans {
		key := paths.Fold(p.Dir)
		if group := byKey[key]; len(group) > 1 {
			p.block("%s collides with %d other album(s); an edition suffix is needed", p.Dir, len(group)-1)
		}
		if other, ok := others[key]; ok {
			p.block("%s collides with the album at %s; an edition suffix is needed", p.Dir, other)
		}
	}
}
