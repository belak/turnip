// Package importer implements import: it discovers album directories,
// matches them to MusicBrainz releases, proposes them, and catalogs
// approved albums. An in-place import takes in directories already under
// the master root and then makes their files match desired state; a
// copying import builds the album in staging and publishes it with one
// directory rename (see copy.go).
package importer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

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
	"github.com/belak/turnip/internal/match"
	"github.com/belak/turnip/internal/mb"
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

// ErrChanged refuses an album whose files changed since they were
// reviewed.
var ErrChanged = errors.New("changed since the proposal; rerun to review it")

// Candidate is one discovered album directory and its proposal.
type Candidate struct {
	// Dir is the album directory: relative to the master root for an
	// in-place import, absolute for a copying import.
	Dir string
	// Source is the absolute source directory of a copying import, or ""
	// for an in-place import.
	Source string
	Read   *inspect.Album
	// Locals are the files as the matcher sees them, aligned with
	// Read.Files.
	Locals []match.Local
	// Plan is an in-place proposal; Copy a copying one.
	Plan *apply.Plan
	Copy *CopyPlan
	// Album is the album as it would be catalogued under the current
	// choice.
	Album *catalog.Album
	// CoverSource names where the cover comes from: an image file, the
	// embedded art, or "" for none.
	CoverSource string
	// Left lists files left in place and not catalogued, with why.
	Left []string
	// Blockers that come from discovery rather than planning.
	Blockers []string

	// Choice is the current proposal; Candidates the releases found for
	// it, ranked.
	Choice     *Choice
	Candidates []*match.Candidate
	Searched   bool
	// Ambiguous lists conflicting release IDs in the tags.
	Ambiguous []string
	// MatchNotes are lookup and search problems.
	MatchNotes []string
	// Review holds blockers found when the choice was planned, such as a
	// release already in the library.
	Review []string

	base     *catalog.Album
	sidecars []sidecar
	claim    string
}

type sidecar struct {
	name  string // relative to the album directory
	kind  string
	track int // paired file index, or -1
	hash  string
	size  int64
	mtime int64
}

// Blocked reports whether the album cannot be imported as proposed.
func (c *Candidate) Blocked() bool { return len(c.AllBlockers()) > 0 }

// AllBlockers lists every reason the album cannot be imported.
func (c *Candidate) AllBlockers() []string {
	out := slices.Clone(c.Blockers)
	out = append(out, c.Review...)
	if c.Plan != nil {
		out = append(out, c.Plan.Blockers...)
	}
	if c.Copy != nil {
		out = append(out, c.Copy.Blockers...)
	}
	return out
}

// Importer discovers, matches, and imports albums.
type Importer struct {
	Root     fsafe.Root
	Policy   catalog.Policy
	Sidecars config.Sidecars
	// Catalog is every album already catalogued.
	Catalog []*catalog.Album
	MB      *mb.Client
	Prefs   match.Prefs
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

// Candidate reads one scanned album directory under the master root. It
// returns nil when every track is already catalogued. Call Match and then
// Replan to propose it.
func (im *Importer) Candidate(ctx context.Context, sa scan.Album, known map[string]bool) *Candidate {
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

	c := &Candidate{Dir: rel}
	if rel == "." {
		c.Blockers = append(c.Blockers, "audio directly in the master root is not an album directory")
		return c
	}
	im.read(ctx, c, sa, func(path string) string {
		r, _ := im.Root.Rel(path)
		return r
	})
	return c
}

// read reads an album's files into the candidate's base album. rel maps
// a file to the path its track row records.
func (im *Importer) read(ctx context.Context, c *Candidate, sa scan.Album, rel func(string) string) {
	c.Read = inspect.Read(sa)
	for _, err := range c.Read.Errs {
		c.Blockers = append(c.Blockers, err.Error())
	}
	if len(c.Read.Files) == 0 {
		return
	}

	a := &catalog.Album{Row: dbq.Album{ID: -1}}
	for i, f := range c.Read.Files {
		info, err := os.Stat(f.Path)
		if err != nil {
			c.Blockers = append(c.Blockers, err.Error())
			return
		}
		id, err := flac.AudioIdentity(ctx, f.Path)
		if err != nil {
			c.Blockers = append(c.Blockers, err.Error())
			return
		}
		artHash := ""
		if f.Front != nil {
			artHash = fsafe.HashBytes(f.Front)
		}
		encoded := catalog.EncodeTags(f.Tags)
		a.Tracks = append(a.Tracks, &catalog.Track{
			Row: dbq.Track{
				ID: TrackID(i), Position: int64(i + 1), Path: rel(f.Path), AudioMd5: id,
				AppliedTags: encoded, AppliedArt: artHash,
				ObservedSize: info.Size(), ObservedMtime: info.ModTime().UnixNano(),
				ObservedTags: encoded, ObservedArt: artHash, ObservedAudio: id,
				SampleRate: int64(f.Audio.SampleRate), BitDepth: int64(f.Audio.BitDepth), Channels: int64(f.Audio.Channels),
			},
			Import: meta.TrackTags{Tags: f.Tags, Disc: c.Read.Discs[i]},
		})
		c.Locals = append(c.Locals, match.Local{
			Name: filepath.Base(f.Path), Tags: f.Tags, DirDisc: c.Read.Discs[i], Length: f.Audio.Length,
			Hint: match.ParseHint(f.Path, f.Tags, c.Read.Discs[i]),
		})
	}
	c.base = a
	im.classify(c, sa, a)
}

// Replan computes the proposal for the candidate's current choice. others
// maps folded desired directories claimed by the catalog or by other
// candidates to who claims them; the candidate's own claim is updated.
func (im *Importer) Replan(ctx context.Context, c *Candidate, others map[string]string) {
	if c.base == nil {
		return
	}
	if c.Choice == nil {
		c.AsIs()
	}
	a := im.effective(c)
	c.Album = a
	c.Review = nil
	if c.Choice.Matched() {
		for _, other := range im.Catalog {
			if other.Release != nil && other.Release.ID == c.Choice.Release.ID {
				c.Review = append(c.Review, fmt.Sprintf("release %s is already in library as %s; replacing a rip is not supported", c.Choice.Release.ID, other.Dir()))
			}
		}
	}
	if c.claim != "" && others[c.claim] == c.Dir {
		delete(others, c.claim)
	}
	c.claim = ""

	if c.Source != "" {
		im.planCopy(ctx, c, others)
		return
	}

	// An existing beets aunique suffix becomes the edition suffix.
	a.Edition = ""
	plain := im.Policy.Desired(a)
	if plain.Paths.Dir != "" && filepath.Base(plain.Paths.Dir) != filepath.Base(c.Dir) {
		if cand := editionSuffixRe.FindString(filepath.Base(c.Dir)); cand != "" {
			a.Edition = cand
			if withSuffix := im.Policy.Desired(a); filepath.Base(withSuffix.Paths.Dir) != filepath.Base(c.Dir) {
				a.Edition = ""
			}
		}
	}
	c.Plan = (&apply.Planner{Root: im.Root, Policy: im.Policy}).Plan(ctx, a, nil)
	if c.Plan.Dir != "" {
		key := paths.Fold(c.Plan.Dir)
		apply.CheckCollisions([]*apply.Plan{c.Plan}, others)
		if _, taken := others[key]; !taken {
			others[key] = c.Dir
			c.claim = key
		}
	}
}

// effective returns the album as the current choice would catalogue it:
// skipped files left out, mapped tracks linked to their release tracks,
// filename hints of local tracks and review pins applied.
func (im *Importer) effective(c *Candidate) *catalog.Album {
	ch := c.Choice
	a := &catalog.Album{Row: dbq.Album{ID: -1}, PendingCover: c.base.PendingCover}
	if ch.Matched() {
		a.Release = ch.Release
		a.Row.Matched, a.Row.MbAlbumid = 1, ch.Release.ID
	}
	kept := map[int64]bool{}
	for i, t := range c.base.Tracks {
		if ch.Disp[i] == SkipFile {
			continue
		}
		tt := *t
		tt.Row.MbReleasetrackid = ""
		if ch.Disp[i] == Mapped {
			tt.Row.MbReleasetrackid = ch.Map.Tracks[i]
		}
		a.Tracks = append(a.Tracks, &tt)
		kept[t.Row.ID] = true
	}
	for _, as := range c.base.Assets {
		if as.TrackID.Valid && !kept[as.TrackID.Int64] {
			continue
		}
		a.Assets = append(a.Assets, as)
	}

	pinned := map[string]bool{}
	for _, p := range ch.Pins {
		if p.TrackID.Valid && !kept[p.TrackID.Int64] {
			continue
		}
		a.Pins = append(a.Pins, p)
		pinned[pinKey(p.TrackID, p.Field)] = true
	}
	for i, l := range c.Locals {
		if ch.Disp[i] == Mapped || ch.Disp[i] == SkipFile || l.Hint.Empty() {
			continue
		}
		hint := func(field, value string) {
			id := sql.NullInt64{Int64: TrackID(i), Valid: true}
			if value == "" || pinned[pinKey(id, field)] || ch.Unpinned[pinKey(id, field)] {
				return
			}
			a.Pins = append(a.Pins, dbq.Pin{AlbumID: -1, TrackID: id, Field: field, Value: value})
		}
		hint("title", l.Hint.Title)
		if l.Hint.Number > 0 {
			hint("number", fmt.Sprint(l.Hint.Number))
		}
		if l.Hint.Disc > 0 {
			hint("disc", fmt.Sprint(l.Hint.Disc))
		}
	}
	return a
}

// IsHint reports whether a pin of the current proposal comes from a
// filename hint.
func (c *Candidate) IsHint(p dbq.Pin) bool {
	if !p.TrackID.Valid || slices.ContainsFunc(c.Choice.Pins, func(o dbq.Pin) bool { return o.Field == p.Field && o.TrackID == p.TrackID }) {
		return false
	}
	return true
}

// Diffs lists the editable fields where the files differ from policy
// applied to the chosen release, for an in-place review. Genre and lyrics
// come from the files anyway, and identifiers, derived fields, and gain
// are never offered.
func (im *Importer) Diffs(c *Candidate) []Diff {
	if c.Album == nil || !c.Choice.Matched() {
		return nil
	}
	bare := *c.Album
	bare.Pins = nil
	up := im.Policy.Upstream(&bare)
	var snaps []meta.TrackTags
	var files []int
	for i, t := range c.base.Tracks {
		if c.Choice.Disp[i] != SkipFile {
			snaps = append(snaps, t.Import)
			files = append(files, i)
		}
	}
	fromFiles := meta.FromTags(snaps)

	var out []Diff
	for _, f := range meta.ScopeFields(meta.AlbumScope) {
		if !offered(f) {
			continue
		}
		file, mbv := fromFiles.Value(f.Name), up.Value(f.Name)
		if !sameValue(f, file, mbv) {
			out = append(out, Diff{Track: -1, Field: f, File: file, MB: mbv})
		}
	}
	for j, i := range files {
		if c.Choice.Disp[i] != Mapped {
			continue
		}
		ft := meta.TrackFromTags(snaps[j])
		for _, f := range meta.ScopeFields(meta.TrackScope) {
			if !offered(f) {
				continue
			}
			file, mbv := ft.Value(f.Name), up.Tracks[j].Value(f.Name)
			if !sameValue(f, file, mbv) {
				out = append(out, Diff{Track: i, Field: f, File: file, MB: mbv})
			}
		}
	}
	return out
}

func offered(f meta.Field) bool {
	return f.Editable && !f.Derived && f.Name != "genre" && f.Name != "lyrics"
}

// Unattended says why --apply cannot import the candidate as proposed, or
// "" when it can: only a release matched by an explicit or tagged ID with
// every file mapped, and for an in-place import no file → MB difference.
func (im *Importer) Unattended(c *Candidate) string {
	ch := c.Choice
	switch {
	case len(c.Ambiguous) > 0:
		return fmt.Sprintf("the files name %d different releases", len(c.Ambiguous))
	case !ch.Matched():
		return "no MusicBrainz release ID match; as-is albums need review"
	case ch.Source != SourceExplicit && ch.Source != SourceTags:
		return "a search result needs review"
	}
	for _, d := range ch.Disp {
		if d != Mapped {
			return "not every file maps to a release track"
		}
	}
	if c.Source == "" {
		if n := len(im.Diffs(c)); n > 0 {
			return fmt.Sprintf("%d field(s) differ between the files and MusicBrainz", n)
		}
	}
	return ""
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
			c.CoverSource = "embedded art"
			if c.Source != "" {
				a.PendingCover = &catalog.PendingCover{Path: art.CoverStem + art.Ext(format), Data: content}
			} else {
				rel := catalog.CoverPath(c.Dir, format)
				a.PendingCover = &catalog.PendingCover{Path: rel, Data: content}
				if abs, err := im.Root.Abs(rel); err != nil {
					c.Blockers = append(c.Blockers, err.Error())
				} else if exists, _ := fsafe.Exists(abs); exists {
					c.Blockers = append(c.Blockers, "cannot extract the embedded cover: "+rel+" exists")
				}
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

// Import catalogs an approved in-place candidate, then makes its files
// match desired state. Every file is reread first, and an album that
// changed since review is refused. Analysis is measured before the commit
// so it commits with the catalog and the accepted snapshot. Cancelling
// ctx after the commit leaves the album catalogued and partly out of
// date, for reconcile to finish.
func (im *Importer) Import(ctx context.Context, d *db.DB, ex *apply.Executor, c *Candidate) error {
	if c.Blocked() {
		return fmt.Errorf("%s is blocked", c.Dir)
	}
	if c.Source != "" {
		return im.importCopy(ctx, d, c)
	}
	work := context.WithoutCancel(ctx)

	if err := im.recheck(c); err != nil {
		return err
	}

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

	var cover *assetRecord
	if pc := c.Album.PendingCover; pc != nil {
		size, mtime, err := im.writeCover(pc)
		if err != nil {
			return err
		}
		cover = &assetRecord{path: pc.Path, hash: fsafe.HashBytes(pc.Data), size: size, mtime: mtime}
	}

	id, err := im.commit(work, d, c, results, cover, nil, nil)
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

// recheck rereads every file of an in-place candidate and its
// destinations, refusing an album that changed since it was reviewed.
func (im *Importer) recheck(c *Candidate) error {
	for _, t := range c.Album.Tracks {
		obs, err := apply.ReadTrack(im.Root, t, t.Row.Path)
		if err != nil {
			return fmt.Errorf("%s: %w", t.Row.Path, err)
		}
		reviewed, err := catalog.DecodeTags(t.Row.ObservedTags)
		if err != nil {
			return err
		}
		if obs.Missing || obs.AudioMismatch || obs.Size != t.Row.ObservedSize || obs.Mtime != t.Row.ObservedMtime ||
			obs.Art != t.Row.ObservedArt || !catalog.SameTags(obs.Tags, reviewed) {
			return fmt.Errorf("%s: %w", t.Row.Path, ErrChanged)
		}
	}
	for _, as := range c.Album.Assets {
		obs, err := apply.ObserveAsset(im.Root, dbq.Asset{}, as.Path, false)
		if err != nil {
			return err
		}
		if obs.Missing || obs.Hash != as.Hash {
			return fmt.Errorf("%s: %w", as.Path, ErrChanged)
		}
	}
	if blockers := apply.Destinations(im.Root, c.Plan); len(blockers) > 0 {
		return fmt.Errorf("destination changed since the proposal: %s", blockers[0])
	}
	return nil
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

// assetRecord is a file an import created, as recorded.
type assetRecord struct {
	path, hash, embed string
	size, mtime       int64
}

// commit records the candidate's album in one transaction: tracks, import
// tags, analysis, assets, pins, edition suffix, the accepted release
// snapshot, and for a copying import its source. tracks, when set,
// replaces each track's row and assets the album's assets (a copying
// import's written state).
func (im *Importer) commit(ctx context.Context, d *db.DB, c *Candidate, results []rsgain.Result, cover *assetRecord,
	written []dbq.Track, assets []dbq.Asset,
) (int64, error) {
	a := c.Album
	if assets == nil {
		assets = a.Assets
	}
	now := catalog.Now()
	var albumID int64
	err := d.Tx(ctx, func(q *dbq.Queries) error {
		var err error
		albumID, err = q.InsertAlbum(ctx, dbq.InsertAlbumParams{MbAlbumid: a.Row.MbAlbumid, Matched: a.Row.Matched, AddedAt: now})
		if err != nil {
			return fmt.Errorf("record album: %w", err)
		}
		ids := map[int64]int64{}
		for i, t := range a.Tracks {
			r := t.Row
			if written != nil {
				r = written[i]
			}
			id, err := q.InsertTrack(ctx, dbq.InsertTrackParams{
				AlbumID: albumID, Position: r.Position, Path: r.Path, AudioMd5: r.AudioMd5,
				AppliedTags: r.AppliedTags, AppliedArt: r.AppliedArt,
				ObservedSize: r.ObservedSize, ObservedMtime: r.ObservedMtime,
				ObservedTags: r.ObservedTags, ObservedArt: r.ObservedArt, ObservedAudio: r.ObservedAudio, ObservedAt: now,
				MbReleasetrackid: t.Row.MbReleasetrackid,
				SampleRate:       r.SampleRate, BitDepth: r.BitDepth, Channels: r.Channels,
			})
			if err != nil {
				return fmt.Errorf("record %s: %w", r.Path, err)
			}
			ids[t.Row.ID] = id
			if err := q.InsertImportTags(ctx, dbq.InsertImportTagsParams{
				TrackID: id, Tags: catalog.EncodeTags(t.Import.Tags), DirDisc: int64(t.Import.Disc), ReadAt: now,
			}); err != nil {
				return fmt.Errorf("record import tags: %w", err)
			}
			if results != nil {
				res := results[i]
				if err := q.SetAnalysis(ctx, dbq.SetAnalysisParams{
					TrackID: id, SettingsKey: rsgain.SettingsKey,
					TrackGain: res.TrackGain, TrackPeak: res.TrackPeak,
					AlbumGain: res.AlbumGain, AlbumPeak: res.AlbumPeak, MeasuredAt: now,
				}); err != nil {
					return fmt.Errorf("record analysis: %w", err)
				}
			}
		}
		for _, as := range assets {
			params := dbq.InsertAssetParams{
				AlbumID: albumID, Kind: as.Kind, Name: as.Name, Path: as.Path,
				Hash: as.Hash, EmbedHash: as.EmbedHash, ObservedSize: as.ObservedSize, ObservedMtime: as.ObservedMtime, ObservedAt: now,
			}
			if as.TrackID.Valid {
				params.TrackID = sql.NullInt64{Int64: ids[as.TrackID.Int64], Valid: true}
			}
			if _, err := q.InsertAsset(ctx, params); err != nil {
				return fmt.Errorf("record %s: %w", as.Name, err)
			}
		}
		if cover != nil {
			if _, err := q.InsertAsset(ctx, dbq.InsertAssetParams{
				AlbumID: albumID, Kind: catalog.Cover, Name: filepath.Base(cover.path), Path: cover.path,
				Hash: cover.hash, EmbedHash: cover.embed, ObservedSize: cover.size, ObservedMtime: cover.mtime, ObservedAt: now,
			}); err != nil {
				return fmt.Errorf("record cover: %w", err)
			}
		}
		var pins []dbq.Pin
		for _, p := range a.Pins {
			p.AlbumID = albumID
			if p.TrackID.Valid {
				p.TrackID.Int64 = ids[p.TrackID.Int64]
			}
			pins = append(pins, p)
		}
		if err := apply.CommitPins(ctx, q, pins, nil); err != nil {
			return err
		}
		if a.Edition != "" {
			if err := q.SetEditionSuffix(ctx, dbq.SetEditionSuffixParams{AlbumID: albumID, Suffix: a.Edition}); err != nil {
				return fmt.Errorf("record edition suffix: %w", err)
			}
		}
		if a.Release != nil {
			resp := c.Choice.Resp
			if err := q.SetRelease(ctx, dbq.SetReleaseParams{
				AlbumID: albumID, Mbid: a.Release.ID, Data: string(resp.Body),
				FetchedAt: resp.FetchedAt.UTC().Format(time.RFC3339Nano), AcceptedAt: now,
			}); err != nil {
				return fmt.Errorf("record release snapshot: %w", err)
			}
		}
		if c.Source != "" {
			if err := q.InsertImportSource(ctx, dbq.InsertImportSourceParams{AlbumID: albumID, Path: c.Source, ImportedAt: now}); err != nil {
				return fmt.Errorf("record import source: %w", err)
			}
		}
		return nil
	})
	return albumID, err
}
