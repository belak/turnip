// Package export makes a profile's derived tree match desired state: it
// plans, per track, the cheapest operation (encode, retag, move, or
// nothing), the album's cover.jpg, ReplayGain measured on the outputs, and
// prunes of outputs whose items were forgotten, then executes them under
// the file safety rules, recording each operation as it completes.
package export

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/apply"
	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/encode"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/mp3"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/roots"
	"github.com/belak/turnip/internal/rsgain"
)

// Output kinds, as stored.
const (
	Audio = "audio"
	Cover = "cover"
)

// Output states, as stored.
const (
	Pending = "pending"
	Applied = "applied"
)

// Ext is the extension of every audio output, and CoverName the cover
// file in each output album directory.
const (
	Ext       = ".mp3"
	CoverName = "cover.jpg"
)

// artVersion names the cover transform in the art key.
const artVersion = "baseline-jpeg-v1"

// Profile is one export profile.
type Profile struct {
	Name        string
	Root        fsafe.Root
	EncoderArgs []string
	ArtMax      int
	// Quality is the JPEG quality of the cover, from [art].
	Quality int
}

// Helpers says which helpers are available and their versions.
type Helpers interface {
	// Get returns a helper's version, or "" and why it is unavailable.
	Get(name string) (string, error)
}

// Planner plans an export of the catalog to one profile.
type Planner struct {
	Profile Profile
	Master  fsafe.Root
	// Policy computes desired metadata and paths; its ReplayGain setting
	// also governs the outputs' gain.
	Policy  catalog.Policy
	Helpers Helpers
	// Cached plans from catalog state alone, reading no file, for status.
	Cached bool
	// Prune says whether this run may prune, so a forgotten output in an
	// album's destination directory will be gone before the album moves
	// there.
	Prune bool
}

// Plan is a whole export.
type Plan struct {
	Albums []*AlbumPlan
	Prunes []*Prune
	// Unowned lists files in the profile root that Turnip does not own.
	Unowned []string
	// UnownedErrs are directories that could not be listed.
	UnownedErrs []error
	prunable    map[string]bool
}

// PruneFailed notes that a prune did not happen, so its file again blocks
// any album moving into its directory.
func (p *Plan) PruneFailed(pr *Prune) {
	delete(p.prunable, paths.Fold(pr.Output.Path))
}

// AlbumPlan is one album's export work.
type AlbumPlan struct {
	Album *catalog.Album
	Meta  *meta.Album
	// Dir is the desired output album directory.
	Dir    string
	Tracks []*TrackPlan
	Cover  *CoverPlan
	// Formats are master formats read while probing, to cache by track
	// ID.
	Formats map[int64]encode.Format
	// Transfers are forgotten outputs at paths this album claims, moved to
	// its items before anything else.
	Transfers []Transfer
	// Measure is set when the outputs need ReplayGain measured first.
	Measure  bool
	AlbumKey string
	// ArtKey identifies the cover transform's input, ArtHash its output,
	// both "" for an album without art.
	ArtKey, ArtHash string
	art             []byte
	// Skip is a format-gate reason the album is skipped; Blockers are
	// other reasons.
	Skip     string
	Blockers []string
	Notes    []string
	// Prunable lists, folded, forgotten outputs this run prunes, which an
	// existing destination directory may hold.
	prunable map[string]bool
}

// TrackPlan is one track's output work.
type TrackPlan struct {
	Track  *catalog.Track
	Index  int
	Output *dbq.Output
	Format encode.Format
	// From is the existing output's path, "" when there is none; To is
	// the desired path.
	From, To string
	Key      encode.Key
	Tags     map[string][]string
	// Encode re-encodes from the master; Retag rewrites tags and art.
	Encode, Retag bool
	// Reason says why the content is rewritten.
	Reason string
	// Record marks bookkeeping only: an output found verified at its path
	// (a pending write that completed, a recovered move, a changed stat).
	Record bool
	// Changes lists what a retag changes.
	Changes []string
	obs     outputObs
}

// Move reports whether the output changes path.
func (t *TrackPlan) Move() bool { return t.From != "" && t.From != t.To }

// CoverPlan is the album's cover.jpg work.
type CoverPlan struct {
	Output   *dbq.Output
	From, To string
	Write    bool
	Reason   string
	Record   bool
	obs      outputObs
}

// Move reports whether the cover changes path.
func (c *CoverPlan) Move() bool { return c.From != "" && c.From != c.To }

// Transfer moves a forgotten output to a live item.
type Transfer struct {
	Output           *dbq.Output
	TrackID, AlbumID int64
}

// Prune deletes a forgotten item's output.
type Prune struct {
	Output dbq.Output
	// Missing is set when the file is already gone; only the row goes.
	Missing bool
	// Keep is set for a pending output whose file is not the one Turnip
	// wrote: the row goes and the file stays, unowned.
	Keep bool
}

// outputObs is an output file as observed.
type outputObs struct {
	path    string
	missing bool
	size    int64
	mtime   int64
	// hash is set when the content was hashed.
	hash string
	// intact reports content equal to the row's.
	intact bool
}

// HasWork reports whether applying the album changes any file or
// ownership a user would see.
func (p *AlbumPlan) HasWork() bool {
	if p.Measure || len(p.Transfers) > 0 {
		return true
	}
	for _, t := range p.Tracks {
		if t.Encode || t.Retag || t.Move() {
			return true
		}
	}
	if c := p.Cover; c != nil && (c.Write || c.Move()) {
		return true
	}
	return false
}

// NeedsRecord reports whether the album has bookkeeping to record.
func (p *AlbumPlan) NeedsRecord() bool {
	for _, t := range p.Tracks {
		if t.Record {
			return true
		}
	}
	return p.Cover != nil && p.Cover.Record
}

// Blocked reports whether the album is skipped.
func (p *AlbumPlan) Blocked() bool { return p.Skip != "" || len(p.Blockers) > 0 }

func (p *AlbumPlan) block(format string, args ...any) {
	p.Blockers = append(p.Blockers, fmt.Sprintf(format, args...))
}

// ArtKey identifies a cover output's input: the master cover's content and
// the transform's settings.
func ArtKey(masterHash string, artMax, quality int) string {
	return hashJSON([]any{artVersion, masterHash, artMax, quality})
}

// AlbumKey identifies an album's outputs for analysis: its tracks and
// their encode keys. Measurements with another key are stale.
func AlbumKey(ids []int64, keys []string) string {
	type pair struct {
		ID  int64  `json:"id"`
		Key string `json:"key"`
	}
	pairs := make([]pair, len(ids))
	for i := range ids {
		pairs[i] = pair{ids[i], keys[i]}
	}
	slices.SortFunc(pairs, func(a, b pair) int { return int(a.ID - b.ID) })
	return hashJSON(pairs)
}

func hashJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // plain values always marshal
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Pipeline returns the profile's encode pipeline with the helper versions
// found.
func (pl *Planner) Pipeline() encode.Pipeline {
	return encode.Pipeline{EncoderArgs: pl.Profile.EncoderArgs, Versions: func(name string) string {
		v, _ := pl.Helpers.Get(name)
		return v
	}}
}

// Plan works out the export of every live album to the profile, given the
// profile's output rows and stored output analysis.
func (pl *Planner) Plan(albums []*catalog.Album, outputs []dbq.Output, analysis []dbq.OutputAnalysis) *Plan {
	plan := &Plan{}
	byTrack, byAlbum := map[int64]*dbq.Output{}, map[int64]*dbq.Output{}
	var forgotten []*dbq.Output
	for i := range outputs {
		o := &outputs[i]
		switch {
		case o.TrackID.Valid:
			byTrack[o.TrackID.Int64] = o
		case o.AlbumID.Valid:
			byAlbum[o.AlbumID.Int64] = o
		default:
			forgotten = append(forgotten, o)
		}
	}
	an := map[int64]dbq.OutputAnalysis{}
	for _, row := range analysis {
		an[row.TrackID] = row
	}

	// Desired paths first, so forgotten outputs at a path a live item
	// claims move to it instead of being pruned.
	type claim struct {
		plan    *AlbumPlan
		trackID int64
		albumID int64
	}
	claims := map[string][]claim{}
	for _, a := range albums {
		p := pl.desired(a)
		plan.Albums = append(plan.Albums, p)
		for _, t := range p.Tracks {
			if t.To != "" {
				claims[paths.Fold(t.To)] = append(claims[paths.Fold(t.To)], claim{plan: p, trackID: t.Track.Row.ID})
			}
		}
		if p.Dir != "" && a.Cover() != nil {
			to := filepath.Join(p.Dir, CoverName)
			claims[paths.Fold(to)] = append(claims[paths.Fold(to)], claim{plan: p, albumID: a.Row.ID})
		}
	}
	for _, o := range forgotten {
		cs := claims[paths.Fold(o.Path)]
		if len(cs) == 0 {
			plan.Prunes = append(plan.Prunes, &Prune{Output: *o})
			continue
		}
		if len(cs) > 1 {
			continue // a collision; each claimant is blocked below
		}
		c := cs[0]
		switch {
		case c.trackID != 0 && o.Kind == Audio && byTrack[c.trackID] == nil:
			moved := *o
			moved.TrackID.Int64, moved.TrackID.Valid = c.trackID, true
			byTrack[c.trackID] = &moved
			c.plan.Transfers = append(c.plan.Transfers, Transfer{Output: &moved, TrackID: c.trackID})
		case c.albumID != 0 && o.Kind == Cover && byAlbum[c.albumID] == nil:
			moved := *o
			moved.AlbumID.Int64, moved.AlbumID.Valid = c.albumID, true
			byAlbum[c.albumID] = &moved
			c.plan.Transfers = append(c.plan.Transfers, Transfer{Output: &moved, AlbumID: c.albumID})
		default:
			c.plan.block("destination %s holds an output of a forgotten album; move or delete it by hand", o.Path)
		}
	}

	prunable := map[string]bool{}
	if pl.Prune {
		for _, pr := range plan.Prunes {
			prunable[paths.Fold(pr.Output.Path)] = true
		}
	}
	plan.prunable = prunable
	for _, p := range plan.Albums {
		p.prunable = prunable
		pl.planAlbum(p, byTrack, byAlbum[p.Album.Row.ID], an)
	}
	checkCollisions(plan.Albums)
	if !pl.Cached {
		for _, p := range plan.Albums {
			if !p.Blocked() {
				p.Blockers = append(p.Blockers, Destinations(pl.Profile.Root, p)...)
			}
		}
		for _, pr := range plan.Prunes {
			pl.observePrune(pr)
		}
		// Outputs found at their desired paths after an interrupted move
		// are owned too.
		owned := slices.Clone(outputs)
		for _, p := range plan.Albums {
			for _, t := range p.Tracks {
				if t.Output != nil && t.obs.intact {
					owned = append(owned, dbq.Output{Path: t.obs.path})
				}
			}
			if c := p.Cover; c != nil && c.Output != nil && c.obs.intact {
				owned = append(owned, dbq.Output{Path: c.obs.path})
			}
		}
		plan.Unowned, plan.UnownedErrs = Unowned(pl.Profile.Root, owned)
	}
	return plan
}

// desired computes an album's desired metadata and output paths.
func (pl *Planner) desired(a *catalog.Album) *AlbumPlan {
	m, pinErrs := pl.Policy.Meta(a)
	p := &AlbumPlan{Album: a, Meta: m, Formats: map[int64]encode.Format{}}
	for _, err := range pinErrs {
		p.block("%v", err)
	}
	p.Blockers = append(p.Blockers, apply.Required(m, a.TrackPaths())...)
	ap := pl.Policy.Renderer.Album(m, a.Edition, Ext)
	for i, err := range ap.TrackErrs {
		if err != nil {
			p.block("track %d path: %v", i+1, err)
		}
	}
	for _, err := range ap.Errs {
		p.block("path: %v", err)
	}
	p.Dir = ap.Dir
	for i, t := range a.Tracks {
		p.Tracks = append(p.Tracks, &TrackPlan{Track: t, Index: i, To: ap.Tracks[i]})
	}
	return p
}

func (pl *Planner) planAlbum(p *AlbumPlan, byTrack map[int64]*dbq.Output, cover *dbq.Output, an map[int64]dbq.OutputAnalysis) {
	pl.checkMaster(p)
	pl.gate(p)
	if p.Blocked() {
		return
	}
	pl.planArt(p, cover)

	pipe := pl.Pipeline()
	for _, t := range p.Tracks {
		t.Output = byTrack[t.Track.Row.ID]
		t.Key = pipe.Key(t.Track.Row.AudioMd5)
		pl.planTrack(p, t)
	}
	pl.planCover(p, cover)
	pl.planGain(p, an)
	pl.planTags(p)
	pl.ensureArt(p)
	pl.checkHelpers(p)
}

// checkMaster skips an album with a missing or replaced master file.
// Export reads the master's audio, never its tags, so stale tags do not
// matter.
func (pl *Planner) checkMaster(p *AlbumPlan) {
	for _, t := range p.Album.Tracks {
		row := t.Row
		if row.ObservedAudio != "" && row.ObservedAudio != row.AudioMd5 {
			p.block("%s: audio differs from the catalog (file replaced outside Turnip)", row.Path)
			continue
		}
		if pl.Cached {
			if row.Missing == 1 {
				p.block("missing master file: %s", row.Path)
			}
			continue
		}
		abs, err := pl.Master.Abs(row.Path)
		if err != nil {
			p.block("%v", err)
			continue
		}
		info, err := os.Lstat(abs)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			p.block("missing master file: %s; restore it or forget the album", row.Path)
		case err != nil:
			p.block("%s: %v", row.Path, err)
		case !info.Mode().IsRegular():
			p.block("%s: not a regular file", row.Path)
		}
	}
}

// gate probes each master file's format and skips the whole album when
// any track is one the encode stage does not take, so the tree never holds
// a partial album. Formats may differ between tracks.
func (pl *Planner) gate(p *AlbumPlan) {
	for _, t := range p.Tracks {
		row := t.Track.Row
		cached := encode.Format{SampleRate: int(row.SampleRate), BitDepth: int(row.BitDepth), Channels: int(row.Channels)}
		if pl.Cached || p.Blocked() {
			t.Format = cached
			if cached.Known() {
				if err := encode.Gate(cached); err != nil && p.Skip == "" {
					p.Skip = fmt.Sprintf("%s: %v", filepath.Base(row.Path), err)
				}
			}
			continue
		}
		abs, err := pl.Master.Abs(row.Path)
		if err != nil {
			p.block("%v", err)
			return
		}
		f, fresh, err := encode.Probe(cached, abs)
		if err != nil {
			p.block("%s: %v", row.Path, err)
			return
		}
		if fresh {
			p.Formats[row.ID] = f
		}
		t.Format = f
		if err := encode.Gate(f); err != nil && p.Skip == "" {
			p.Skip = fmt.Sprintf("%s: %v", filepath.Base(row.Path), err)
		}
	}
}

// planArt works out the album's cover output: the master cover through the
// art policy at the profile's art_max, a baseline JPEG that is both
// cover.jpg and the embedded art. The image is only computed when the
// cover output's art key is out of date.
func (pl *Planner) planArt(p *AlbumPlan, cover *dbq.Output) {
	asset := p.Album.Cover()
	if asset == nil {
		return
	}
	p.ArtKey = ArtKey(asset.Hash, pl.Profile.ArtMax, pl.Profile.Quality)
	if cover != nil && cover.EncodeKey == p.ArtKey && cover.State == Applied {
		p.ArtHash = cover.Hash
		if !pl.Cached {
			if err := pl.checkMasterCover(asset); err != nil {
				p.block("%v", err)
			}
		}
		return
	}
	if pl.Cached {
		p.ArtHash = "unknown"
		return
	}
	data, err := pl.Art(p)
	if err != nil {
		p.block("%v", err)
		return
	}
	p.ArtHash = fsafe.HashBytes(data)
}

// ensureArt computes the cover image when the album writes it or embeds
// it. Should it differ from the recorded cover output, as after a change to
// the image encoder, the cover is rewritten too so both stay one image.
func (pl *Planner) ensureArt(p *AlbumPlan) {
	if pl.Cached || p.ArtKey == "" || p.Blocked() {
		return
	}
	needed := p.Measure || (p.Cover != nil && p.Cover.Write)
	for _, t := range p.Tracks {
		needed = needed || t.Encode || t.Retag
	}
	if !needed {
		return
	}
	data, err := pl.Art(p)
	if err != nil {
		p.block("%v", err)
		return
	}
	if h := fsafe.HashBytes(data); h != p.ArtHash {
		p.ArtHash = h
		if c := p.Cover; c != nil && !c.Write {
			c.Write, c.Reason = true, "image re-encoded"
		}
		pl.planTags(p)
	}
}

// checkMasterCover refuses a master cover that is missing or no longer
// has the content the catalog recorded, rehashing it only when its stat
// changed since it was observed.
func (pl *Planner) checkMasterCover(asset *dbq.Asset) error {
	abs, err := pl.Master.Abs(asset.Path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("missing master cover %s; restore it, then run: turnip reconcile", asset.Path)
	}
	if err != nil {
		return err
	}
	if info.Size() == asset.ObservedSize && info.ModTime().UnixNano() == asset.ObservedMtime {
		return nil
	}
	h, _, err := fsafe.Hash(abs)
	if err != nil {
		return err
	}
	if h != asset.Hash {
		return fmt.Errorf("master cover %s changed outside Turnip; run: turnip reconcile", asset.Path)
	}
	return nil
}

// Art returns the album's cover output image, computing it from the master
// cover when needed. The master cover must still hold the content the
// catalog recorded; a cover changed outside Turnip is adopted by
// reconcile first.
func (pl *Planner) Art(p *AlbumPlan) ([]byte, error) {
	if p.art != nil {
		return p.art, nil
	}
	asset := p.Album.Cover()
	if asset == nil {
		return nil, nil
	}
	abs, err := pl.Master.Abs(asset.Path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("missing master cover %s; restore it, then run: turnip reconcile", asset.Path)
	}
	if err != nil {
		return nil, err
	}
	if fsafe.HashBytes(data) != asset.Hash {
		return nil, fmt.Errorf("master cover %s changed outside Turnip; run: turnip reconcile", asset.Path)
	}
	pol := art.Policy{EmbedMax: pl.Profile.ArtMax, Quality: pl.Profile.Quality}
	out, err := pol.Embedded(data)
	if err != nil {
		return nil, fmt.Errorf("master cover %s: %w", asset.Path, err)
	}
	p.art = out
	return out, nil
}

// observe stats an output at its recorded path, hashing it unless an
// applied output's stat is unchanged.
func (pl *Planner) observe(o *dbq.Output, rel string) (outputObs, error) {
	obs := outputObs{path: rel}
	if pl.Cached {
		obs.size, obs.mtime, obs.hash = o.Size, o.Mtime, o.Hash
		obs.intact = o.State == Applied
		return obs, nil
	}
	abs, err := pl.Profile.Root.Abs(rel)
	if err != nil {
		return obs, err
	}
	info, err := os.Lstat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		obs.missing = true
		return obs, nil
	}
	if err != nil {
		return obs, err
	}
	if !info.Mode().IsRegular() {
		return obs, &fsafe.PathError{Path: rel, Reason: "not a regular file"}
	}
	obs.size, obs.mtime = info.Size(), info.ModTime().UnixNano()
	if rel == o.Path && o.State == Applied && obs.size == o.Size && obs.mtime == o.Mtime {
		obs.hash, obs.intact = o.Hash, true
		return obs, nil
	}
	obs.hash, _, err = fsafe.Hash(abs)
	if err != nil {
		return obs, err
	}
	obs.intact = obs.hash == o.Hash && obs.size == o.Size
	return obs, nil
}

// locate observes an output at its recorded path and, when that is
// missing, at its desired path, where a move that was not recorded left
// it.
func (pl *Planner) locate(o *dbq.Output, to string) (outputObs, error) {
	obs, err := pl.observe(o, o.Path)
	if err != nil || !obs.missing || to == "" || to == o.Path {
		return obs, err
	}
	moved, err := pl.observe(o, to)
	if err == nil && !moved.missing && moved.intact {
		return moved, nil
	}
	return obs, nil
}

func (pl *Planner) planTrack(p *AlbumPlan, t *TrackPlan) {
	o := t.Output
	if o == nil {
		t.Encode, t.Reason = true, "new"
		return
	}
	obs, err := pl.locate(o, t.To)
	if err != nil {
		p.block("%v", err)
		return
	}
	t.obs = obs
	switch {
	case obs.missing:
		t.Encode, t.Reason = true, "missing; recreating"
		return
	case obs.intact:
		t.From = obs.path
		t.Record = obs.path != o.Path || o.State == Pending || obs.mtime != o.Mtime
	case o.State == Pending && o.PrevHash == "" && !pl.Cached:
		p.block("%s: a file Turnip did not write is where an interrupted export was publishing; move it away", obs.path)
		return
	default:
		t.From = obs.path
		t.Reason = "modified outside Turnip; replacing"
		if o.State == Pending {
			t.Reason = "interrupted write; replacing"
		}
		// A changed file whose audio frames are intact only needs its
		// tags rewritten, unless its encode key is out of date too.
		stored, err := encode.ParseKey(o.EncodeKey)
		if err == nil && t.Key.Matches(stored) && o.FrameHash != "" && !pl.Cached {
			if abs, err := pl.Profile.Root.Abs(obs.path); err == nil {
				if fh, err := mp3.FrameHash(abs); err == nil && fh == o.FrameHash {
					t.Retag = true
					return
				}
			}
		}
		t.Encode = true
		return
	}

	stored, err := encode.ParseKey(o.EncodeKey)
	if err != nil || !t.Key.Matches(stored) {
		t.Encode, t.Reason = true, keyChange(t.Key, stored)
	}
}

// keyChange says what about an encode key changed.
func keyChange(want, stored encode.Key) string {
	if want.Source != stored.Source {
		return "master audio changed"
	}
	if len(want.Stages) != len(stored.Stages) {
		return "encode stages changed"
	}
	for i, s := range want.Stages {
		o := stored.Stages[i]
		switch {
		case !slices.Equal(s.Args, o.Args):
			return s.Helper + " arguments changed"
		case s.Version != "" && s.Version != o.Version:
			return fmt.Sprintf("%s %s -> %s", s.Helper, o.Version, s.Version)
		}
	}
	return "encode settings changed"
}

func (pl *Planner) planCover(p *AlbumPlan, o *dbq.Output) {
	if p.ArtKey == "" {
		if o != nil {
			p.Notes = append(p.Notes, fmt.Sprintf("%s is owned but the album has no master cover; left in place", o.Path))
		}
		return
	}
	c := &CoverPlan{Output: o, To: filepath.Join(p.Dir, CoverName)}
	p.Cover = c
	if o == nil {
		c.Write, c.Reason = true, "new"
		return
	}
	obs, err := pl.locate(o, c.To)
	if err != nil {
		p.block("%v", err)
		return
	}
	c.obs = obs
	switch {
	case obs.missing:
		c.Write, c.Reason = true, "missing; recreating"
	case !obs.intact && o.State == Pending && o.PrevHash == "" && !pl.Cached:
		p.block("%s: a file Turnip did not write is where an interrupted export was publishing; move it away", obs.path)
	case !obs.intact:
		c.From, c.Write, c.Reason = obs.path, true, "modified outside Turnip; replacing"
		if o.State == Pending {
			c.Reason = "interrupted write; replacing"
		}
	default:
		c.From = obs.path
		c.Record = obs.path != o.Path || o.State == Pending || obs.mtime != o.Mtime
		if o.EncodeKey != p.ArtKey {
			c.Write, c.Reason = true, "master cover or art settings changed"
		}
	}
}

// planGain decides whether the album's outputs need ReplayGain measured:
// when enabled and a track has no measurement with the current settings
// and album key, or any track is encoded.
func (pl *Planner) planGain(p *AlbumPlan, an map[int64]dbq.OutputAnalysis) {
	ids := make([]int64, len(p.Tracks))
	keys := make([]string, len(p.Tracks))
	for i, t := range p.Tracks {
		ids[i] = t.Track.Row.ID
		if t.Output != nil && !t.Encode {
			keys[i] = t.Output.EncodeKey
		} else {
			keys[i] = t.Key.String()
		}
	}
	p.AlbumKey = AlbumKey(ids, keys)
	if !pl.Policy.ReplayGain {
		return
	}
	for _, t := range p.Tracks {
		a, ok := an[t.Track.Row.ID]
		if t.Encode || !ok || a.SettingsKey != rsgain.SettingsKey || a.AlbumKey != p.AlbumKey {
			p.Measure = true
		}
	}
	if p.Measure {
		return
	}
	for _, t := range p.Tracks {
		t.Tags = withGain(p.Meta.Tags(p.Meta.Tracks[t.Index]), an[t.Track.Row.ID])
	}
}

// withGain adds measured gain to an output's tags.
func withGain(tags map[string][]string, a dbq.OutputAnalysis) map[string][]string {
	return catalog.WithAnalysis(tags, rsgain.Result{
		TrackGain: a.TrackGain, TrackPeak: a.TrackPeak, AlbumGain: a.AlbumGain, AlbumPeak: a.AlbumPeak,
	})
}

// planTags sets each track's desired tags and decides retags: an existing
// output whose tags or embedded art differ. While gain is to be measured,
// gain tags are compared after measuring.
func (pl *Planner) planTags(p *AlbumPlan) {
	for _, t := range p.Tracks {
		if t.Tags == nil {
			t.Tags = p.Meta.Tags(p.Meta.Tracks[t.Index])
		}
		if t.Output == nil || t.Encode {
			continue
		}
		stored, err := catalog.DecodeTags(t.Output.Tags)
		if err != nil {
			stored = nil
		}
		t.Changes = TagChanges(stored, t.Tags, t.Output.Art, p.ArtHash, p.Measure)
		if len(t.Changes) > 0 {
			t.Retag = true
		}
	}
}

// TagChanges lists the tags that differ between an output's written tags
// and desired: + added, - removed, ~ changed. Gain tags are left out while
// gain is to be measured.
func TagChanges(written, desired map[string][]string, writtenArt, desiredArt string, measuring bool) []string {
	var out []string
	for _, tag := range catalog.TagDiff(written, desired) {
		if measuring && strings.HasPrefix(tag, "REPLAYGAIN_") {
			continue
		}
		switch {
		case written[tag] == nil:
			out = append(out, "+"+tag)
		case desired[tag] == nil:
			out = append(out, "-"+tag)
		default:
			out = append(out, "~"+tag)
		}
	}
	if writtenArt != desiredArt {
		switch {
		case writtenArt == "":
			out = append(out, "+"+apply.ArtTag)
		case desiredArt == "":
			out = append(out, "-"+apply.ArtTag)
		default:
			out = append(out, "~"+apply.ArtTag)
		}
	}
	return out
}

// checkHelpers skips an album whose work needs a helper that is missing.
// Retags and moves need none.
func (pl *Planner) checkHelpers(p *AlbumPlan) {
	if pl.Cached || p.Blocked() {
		return
	}
	need := map[string]bool{}
	for _, t := range p.Tracks {
		if t.Encode {
			need[encode.FLAC], need[encode.LAME] = true, true
		}
	}
	if p.Measure {
		need["rsgain"] = true
	}
	for _, name := range []string{encode.FLAC, encode.LAME, "rsgain"} {
		if !need[name] {
			continue
		}
		if _, err := pl.Helpers.Get(name); err != nil {
			p.block("%v; see turnip doctor", err)
		}
	}
}

func (pl *Planner) observePrune(pr *Prune) {
	o := &pr.Output
	abs, err := pl.Profile.Root.Abs(o.Path)
	if err != nil {
		pr.Keep = true
		return
	}
	info, err := os.Lstat(abs)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		pr.Missing = true
	case err != nil || !info.Mode().IsRegular():
		pr.Keep = true
	case o.State == Pending:
		// A pending write may never have been published; only a file
		// with the content Turnip wrote is its own.
		if h, _, err := fsafe.Hash(abs); err != nil || h != o.Hash {
			pr.Keep = true
		}
	}
}

// checkCollisions blocks albums whose output directories fold to the same
// name.
func checkCollisions(plans []*AlbumPlan) {
	byKey := map[string][]*AlbumPlan{}
	for _, p := range plans {
		if p.Dir != "" {
			byKey[paths.Fold(p.Dir)] = append(byKey[paths.Fold(p.Dir)], p)
		}
	}
	for _, p := range plans {
		if group := byKey[paths.Fold(p.Dir)]; len(group) > 1 {
			p.block("%s collides with %d other album(s); an edition suffix is needed", p.Dir, len(group)-1)
		}
	}
}

// currentDir is the directory holding the album's existing outputs, or ""
// when it has none.
func (p *AlbumPlan) currentDir() string {
	var dirs []string
	for _, t := range p.Tracks {
		if t.From != "" {
			dirs = append(dirs, filepath.Dir(t.From))
		}
	}
	if len(dirs) == 0 {
		return ""
	}
	dir := dirs[0]
	for _, d := range dirs[1:] {
		for d != dir && !strings.HasPrefix(d, dir+string(filepath.Separator)) && dir != "." {
			dir = filepath.Dir(dir)
		}
	}
	return dir
}

// Destinations applies the no-clobber and destination directory rules to
// every output the album writes or moves. Its own outputs, and forgotten
// outputs this run prunes, may already be there; anything else blocks
// the album. Execution calls it again, since the tree can change while a
// proposal is reviewed.
func Destinations(root fsafe.Root, p *AlbumPlan) []string {
	var out []string
	block := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }

	own, ownDirs := map[string]bool{}, map[string]bool{}
	addOwn := func(rel string) {
		own[paths.Fold(rel)] = true
		for dir := filepath.Dir(rel); dir != "."; dir = filepath.Dir(dir) {
			ownDirs[paths.Fold(dir)] = true
		}
	}
	type dest struct{ from, to string }
	var dests []dest
	for _, t := range p.Tracks {
		if t.From != "" {
			addOwn(t.From)
		}
		if t.To != "" && t.From != t.To {
			dests = append(dests, dest{t.From, t.To})
		}
	}
	if c := p.Cover; c != nil {
		if c.From != "" {
			addOwn(c.From)
		}
		if c.From != c.To {
			dests = append(dests, dest{c.From, c.To})
		}
	}
	mine := func(rel string) bool { return own[paths.Fold(rel)] || p.prunable[paths.Fold(rel)] }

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
				if mine(existing) || ownDirs[paths.Fold(existing)] {
					continue
				}
				block("destination %s collides with existing %s", to, existing)
				return
			}
			parent = filepath.Join(parent, part)
		}
	}
	for _, d := range dests {
		abs, err := root.Abs(d.to)
		if err != nil {
			block("%v", err)
			continue
		}
		exists, err := fsafe.Exists(abs)
		switch {
		case err != nil:
			block("%s: %v", d.to, err)
			continue
		case exists && !mine(d.to):
			if d.from == "" || !sameFile(root, d.from, d.to) {
				block("destination exists and is not this album's output: %s", d.to)
				continue
			}
		}
		folded(d.to)
	}

	if p.Dir == "" || paths.Fold(p.Dir) == paths.Fold(p.currentDir()) {
		return out
	}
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
		if !mine(rel) {
			return fmt.Errorf("destination directory holds other files: %s", rel)
		}
		return nil
	})
	if err != nil {
		out = append(out, err.Error())
	}
	return out
}

func sameFile(root fsafe.Root, a, b string) bool {
	ia, err := os.Lstat(filepath.Join(root.Path, a))
	if err != nil {
		return false
	}
	ib, err := os.Lstat(filepath.Join(root.Path, b))
	if err != nil {
		return false
	}
	return os.SameFile(ia, ib)
}

// Unowned walks the profile root, skipping its state directory, and lists
// the files no output row owns. Turnip never deletes them.
func Unowned(root fsafe.Root, outputs []dbq.Output) ([]string, []error) {
	owned := map[string]bool{}
	for _, o := range outputs {
		owned[o.Path] = true
	}
	var out []string
	var errs []error
	_ = filepath.WalkDir(root.Path, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			errs = append(errs, err)
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == root.Path {
			return nil
		}
		rel, _ := root.Rel(path)
		if d.IsDir() {
			if rel == roots.StateDir {
				return filepath.SkipDir
			}
			return nil
		}
		if !owned[rel] {
			out = append(out, rel)
		}
		return nil
	})
	return out, errs
}
