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
	"time"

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
	// Pins are proposed pins, committed with the plan's other intent just
	// before its files are written. The album's desired state already
	// includes them.
	Pins []dbq.Pin
	// Unpins are pins to remove, by album, track, and field, committed
	// with Pins.
	Unpins []dbq.Pin
	// Release, when set, is a fetched MusicBrainz release that becomes
	// the album's accepted snapshot, committed with Pins.
	Release *ReleaseUpdate
	// Blockers skip the album; each names the reason.
	Blockers []string
	// Notes are informational lines for the proposal.
	Notes []string
}

// ReleaseUpdate is a release snapshot to accept.
type ReleaseUpdate struct {
	MBID      string
	Data      []byte
	FetchedAt time.Time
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

// Plan observes an album's files and works out what to change. approved
// holds, by track ID, observations the user reviewed and chose to
// overwrite or pin from; they replace the last applied state as the
// baseline, and a file that changed since then is blocked rather than
// silently accepted.
func (pl *Planner) Plan(ctx context.Context, a *catalog.Album, approved map[int64]TrackObs) *Plan {
	d := pl.Policy.Desired(a)
	p := &Plan{Album: a, Desired: d, Dir: d.Paths.Dir, Measure: d.NeedsAnalysis}
	for _, err := range d.PinErrs {
		p.block("%v", err)
	}
	checkRequired(p)
	for i, err := range d.Paths.TrackErrs {
		if err != nil {
			p.block("track %d path: %v", i+1, err)
		}
	}
	for _, err := range d.Paths.Errs {
		p.block("path: %v", err)
	}

	pl.planCover(p)
	pl.planTracks(ctx, p, approved)
	pl.planSidecars(p)
	if len(p.Blockers) == 0 {
		p.Blockers = append(p.Blockers, Destinations(pl.Root, p)...)
	}
	return p
}

// checkRequired blocks an album missing a required field: album,
// albumartist, or a track's title or number.
func checkRequired(p *Plan) {
	names := make([]string, len(p.Album.Tracks))
	for i, t := range p.Album.Tracks {
		names[i] = t.Row.Path
	}
	p.Blockers = append(p.Blockers, Required(p.Desired.Meta, names)...)
}

// Required lists the required fields an album's desired metadata lacks,
// naming each track by names[i].
func Required(m *meta.Album, names []string) []string {
	var out []string
	if m.Album == "" {
		out = append(out, "no album title (ALBUM); tag it before importing")
	}
	if m.AlbumArtist == "" {
		out = append(out, "no album artist (ALBUMARTIST); tag it before importing")
	}
	for i, t := range m.Tracks {
		if t.Title == "" {
			out = append(out, fmt.Sprintf("%s: no title (TITLE)", names[i]))
		}
		if t.Number == 0 {
			out = append(out, fmt.Sprintf("%s: no track number (TRACKNUMBER)", names[i]))
		}
	}
	return out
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

func (pl *Planner) planTracks(ctx context.Context, p *Plan, approved map[int64]TrackObs) {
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
		if reviewed, ok := approved[t.Row.ID]; ok {
			if !obs.Same(reviewed) {
				p.block("%s changed again while its conflict was reviewed; rerun to review it", tp.From)
				continue
			}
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
	pl.checkCues(p)
}

// checkCues reports cue sheets whose FILE references will not match a
// track after the proposed renames. Cue contents are never rewritten.
func (pl *Planner) checkCues(p *Plan) {
	desired, current := map[string]bool{}, map[string]bool{}
	for _, t := range p.Tracks {
		desired[t.To] = true
		current[t.From] = true
	}
	for _, a := range p.Sidecars {
		if a.Drop || !strings.EqualFold(filepath.Ext(a.Name), ".cue") {
			continue
		}
		abs, err := pl.Root.Abs(a.From)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		for _, ref := range CueFiles(data) {
			if note := CueNote(a.Name, ref, a.From, a.To, desired, current); note != "" {
				p.Notes = append(p.Notes, note)
			}
		}
	}
}

// CueNote reports a cue FILE reference that will not match a track: ref
// is resolved from the cue's desired location to and checked against the
// desired track paths, and against the current ones from its location
// from to word the note.
func CueNote(name, ref, from, to string, desired, current map[string]bool) string {
	ref = filepath.Clean(strings.ReplaceAll(ref, `\`, "/"))
	if desired[filepath.Join(filepath.Dir(to), ref)] {
		return ""
	}
	why := "does not match any track"
	if current[filepath.Join(filepath.Dir(from), ref)] {
		why = "will no longer match its track after the renames"
	}
	return fmt.Sprintf("cue %s: FILE %q %s (cue sheets are not rewritten)", name, ref, why)
}

// CueFiles returns the FILE references of a cue sheet, in order.
func CueFiles(data []byte) []string {
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if len(line) < 5 || !strings.EqualFold(line[:5], "FILE ") {
			continue
		}
		rest := strings.TrimSpace(line[5:])
		if strings.HasPrefix(rest, `"`) {
			if end := strings.Index(rest[1:], `"`); end >= 0 {
				out = append(out, rest[1:1+end])
			}
			continue
		}
		// Unquoted: the name runs up to the file type at the end.
		if i := strings.LastIndexByte(rest, ' '); i > 0 {
			rest = rest[:i]
		}
		out = append(out, rest)
	}
	return out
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

// Destinations applies the no-clobber and destination directory rules to
// every move and returns the blockers. Besides exact paths, each
// destination component is compared, after case and Unicode folding, with
// the entries already in its parent directory: only this album's own files
// and the directories holding them may fold to the same name. Apply calls
// it again, since destinations can change while a proposal is reviewed.
func Destinations(root fsafe.Root, p *Plan) []string {
	var out []string
	block := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }

	own, ownDirs := map[string]bool{}, map[string]bool{}
	addOwn := func(rel string) {
		own[paths.Fold(rel)] = true
		for dir := filepath.Dir(rel); dir != "."; dir = filepath.Dir(dir) {
			ownDirs[paths.Fold(dir)] = true
		}
	}
	for _, t := range p.Tracks {
		addOwn(t.From)
	}
	for _, a := range p.assets() {
		addOwn(a.From)
	}

	listings := map[string][]string{}
	list := func(dir string) []string {
		if names, ok := listings[dir]; ok {
			return names
		}
		var names []string
		if entries, err := os.ReadDir(filepath.Join(root.Path, dir)); err == nil {
			for _, e := range entries {
				names = append(names, e.Name())
			}
		}
		listings[dir] = names
		return names
	}
	folded := func(to string) {
		parent := "."
		for _, part := range strings.Split(to, string(filepath.Separator)) {
			for _, name := range list(parent) {
				if name == part || paths.Fold(name) != paths.Fold(part) {
					continue
				}
				existing := filepath.Join(parent, name)
				if own[paths.Fold(existing)] || ownDirs[paths.Fold(existing)] {
					continue
				}
				block("destination %s collides with existing %s", to, existing)
				return
			}
			parent = filepath.Join(parent, part)
		}
	}
	check := func(from, to string) {
		if from == to || to == "" {
			return
		}
		abs, err := root.Abs(to)
		if err != nil {
			block("%v", err)
			return
		}
		exists, err := fsafe.Exists(abs)
		switch {
		case err != nil:
			block("%s: %v", to, err)
			return
		case exists:
			if same, _ := sameFile(root, from, to); !same && !own[paths.Fold(to)] {
				block("destination exists and is not this album's: %s", to)
				return
			}
		}
		folded(to)
	}
	for _, t := range p.Tracks {
		check(t.From, t.To)
	}
	for _, a := range p.assets() {
		if a.Move() {
			check(a.From, a.To)
		}
	}

	if p.Dir == "" || paths.Fold(p.Dir) == paths.Fold(p.Album.Dir()) {
		return out
	}
	// An existing destination album directory may hold only this album's
	// files.
	abs, err := root.Abs(p.Dir)
	if err != nil {
		return append(out, err.Error())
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
		rel, _ := root.Rel(path)
		if !own[paths.Fold(rel)] {
			return fmt.Errorf("destination directory holds other files: %s", rel)
		}
		return nil
	})
	if err != nil {
		out = append(out, err.Error())
	}
	return out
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
