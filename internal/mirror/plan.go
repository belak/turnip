// Package mirror keeps a derived tree in line with the library. Each
// track gets the cheapest operation (encode, retag, move, or nothing),
// each album its cover.jpg, and anything else in the mirror root is
// deleted. Writes are staged, verified, and recorded as they complete.
package mirror

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/encode"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/glob"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/mp3"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rsgain"
)

// File kinds, as stored.
const (
	Audio = "audio"
	Cover = "cover"
)

// CoverName is the cover file in each mirror album directory.
const CoverName = "cover.jpg"

// artVersion names the cover transform in the art key.
const artVersion = "baseline-jpeg-v1"

// Mirror is one configured mirror.
type Mirror struct {
	Name    string
	Root    fsafe.Root
	Format  string
	Encoder []string
	// Cover writes cover.jpg; Embed embeds the same image in each file.
	Cover, Embed bool
	ArtMax       int
	Quality      int
	Include      []string
	Exclude      []string
	ReplayGain   bool
}

// FromConfig builds a mirror from its config. quality is [art]'s JPEG
// quality, and replayGain [analysis]'s setting.
func FromConfig(name string, c config.Mirror, quality int, replayGain bool) (Mirror, error) {
	root, err := fsafe.NewRoot(c.Root)
	if err != nil {
		return Mirror{}, err
	}
	return Mirror{
		Name: name, Root: root, Format: c.Format, Encoder: c.Encoder,
		Cover: slices.Contains(c.Art, config.ArtCover), Embed: slices.Contains(c.Art, config.ArtEmbedded),
		ArtMax: c.ArtMax, Quality: quality, Include: c.Include, Exclude: c.Exclude, ReplayGain: replayGain,
	}, nil
}

// Ext is the extension of the mirror's audio files.
func (m Mirror) Ext() string {
	if m.Format == config.FormatFLAC {
		return ".flac"
	}
	return ".mp3"
}

// includes reports whether a library-relative track path passes the
// mirror's filter.
func (m Mirror) includes(rel string) bool {
	if len(m.Include) > 0 && !glob.Any(m.Include, rel) {
		return false
	}
	return !glob.Any(m.Exclude, rel)
}

// Planner plans one mirror.
type Planner struct {
	Mirror   Mirror
	Master   fsafe.Root
	Renderer *paths.Renderer
	// Versions returns a helper's version, or "" when it is missing.
	Versions func(helper string) string
}

// Plan is the work to bring a mirror up to date.
type Plan struct {
	Albums  []*AlbumPlan
	Deletes []*Delete
}

// Delete is a file in the mirror root to remove.
type Delete struct {
	Path string
	// Row is the file's record, nil for a file turnip did not write.
	Row    *dbq.MirrorFile
	Reason string
	// Album is the library album it came from, "" when there is none.
	Album string
}

// AlbumPlan is one album's mirror work.
type AlbumPlan struct {
	Album *catalog.Album
	// Dir is the album directory in the mirror.
	Dir    string
	Tracks []*TrackPlan
	Cover  *CoverPlan
	// Measure is set when ReplayGain is to be measured on the mirror's
	// files first.
	Measure  bool
	AlbumKey string
	// ArtKey identifies the mirror's cover image, "" without art; Master
	// is the master cover it derives from.
	ArtKey string
	master []byte
	art    []byte
	// Skip is why the album is left out, such as an audio format the
	// encoder does not take; Errs are problems to fix first.
	Skip string
	Errs []string
}

// TrackPlan is one track's mirror work.
type TrackPlan struct {
	Track *catalog.Track
	// Master is the track's path relative to the master root.
	Master string
	Row    *dbq.MirrorFile
	// From is the mirror file now, "" when there is none; To where it
	// belongs.
	From, To string
	Key      encode.Key
	Values   meta.Values
	Tags     map[string][]string
	// Encode writes the file from the master; Retag rewrites its tags and
	// art.
	Encode, Retag bool
	Reason        string
	// Record marks a file found intact somewhere its record does not say.
	Record bool
	obs    obs
}

// Move reports whether the file changes path.
func (t *TrackPlan) Move() bool { return t.From != "" && t.From != t.To }

// CoverPlan is the album's cover.jpg work.
type CoverPlan struct {
	Row      *dbq.MirrorFile
	From, To string
	Write    bool
	Record   bool
	obs      obs
}

// Move reports whether the cover changes path.
func (c *CoverPlan) Move() bool { return c.From != "" && c.From != c.To }

// obs is a mirror file as observed.
type obs struct {
	path    string
	missing bool
	size    int64
	mtime   int64
	hash    string
	// intact reports content equal to the record's.
	intact bool
}

// HasWork reports whether the album writes, moves, or records anything.
func (p *AlbumPlan) HasWork() bool {
	if p.Measure {
		return true
	}
	for _, t := range p.Tracks {
		if t.Encode || t.Retag || t.Move() || t.Record {
			return true
		}
	}
	c := p.Cover
	return c != nil && (c.Write || c.Move() || c.Record)
}

func (p *AlbumPlan) fail(format string, args ...any) {
	p.Errs = append(p.Errs, fmt.Sprintf(format, args...))
}

// Key returns a track's encode key: the lame pipeline for MP3, or a plain
// copy of the audio for FLAC.
func (pl *Planner) Key(audioID string) encode.Key {
	if pl.Mirror.Format == config.FormatFLAC {
		return encode.Key{Source: audioID, Stages: []encode.Stage{{Name: "copy"}}}
	}
	return encode.Pipeline{EncoderArgs: pl.Mirror.Encoder, Versions: pl.Versions}.Key(audioID)
}

// Plan works out the mirror's work for the library's albums, given the
// mirror's records and the ReplayGain measured on its files.
func (pl *Planner) Plan(albums []*catalog.Album, rows []dbq.MirrorFile, gains []dbq.MirrorGain) (*Plan, error) {
	plan := &Plan{}
	byTrack, byAlbum := map[int64]*dbq.MirrorFile{}, map[int64]*dbq.MirrorFile{}
	for i := range rows {
		r := &rows[i]
		switch {
		case r.TrackID.Valid:
			byTrack[r.TrackID.Int64] = r
		case r.AlbumID.Valid:
			byAlbum[r.AlbumID.Int64] = r
		default:
			plan.Deletes = append(plan.Deletes, &Delete{Path: r.Path, Row: r, Reason: "left the library"})
		}
	}
	gainByTrack := map[int64]dbq.MirrorGain{}
	for _, g := range gains {
		gainByTrack[g.TrackID] = g
	}

	for _, a := range albums {
		p := pl.planAlbum(a, byTrack, gainByTrack, plan)
		cover := byAlbum[a.ID]
		pl.planCover(p, cover, plan)
		if p != nil && len(p.Tracks) > 0 {
			plan.Albums = append(plan.Albums, p)
		}
	}
	if err := pl.strays(plan); err != nil {
		return nil, err
	}
	return plan, nil
}

func (pl *Planner) planAlbum(a *catalog.Album, byTrack map[int64]*dbq.MirrorFile, gains map[int64]dbq.MirrorGain, plan *Plan) *AlbumPlan {
	values := a.Values()
	rendered := pl.Renderer.Album(values, pl.Mirror.Ext())
	p := &AlbumPlan{Album: a, Dir: rendered.Dir}
	for i, t := range a.Tracks {
		row := byTrack[t.ID]
		master := a.TrackPath(t)
		if !pl.Mirror.includes(master) {
			if row != nil {
				plan.Deletes = append(plan.Deletes, &Delete{Path: row.Path, Row: row, Reason: "left the filter", Album: a.Path})
			}
			continue
		}
		p.Tracks = append(p.Tracks, &TrackPlan{
			Track: t, Master: master, Row: row, To: rendered.Tracks[i], Values: values[i], Key: pl.Key(t.AudioID),
		})
		if err := rendered.TrackErrs[i]; err != nil {
			p.fail("%s: path: %v", t.File, err)
		}
	}
	if len(p.Tracks) == 0 {
		return p
	}
	for _, err := range rendered.Errs {
		p.fail("path: %v", err)
	}
	pl.checkMaster(p)
	if p.Skip != "" || len(p.Errs) > 0 {
		return p
	}
	if err := pl.planArt(p); err != nil {
		p.fail("cover: %v", err)
		return p
	}
	for _, t := range p.Tracks {
		pl.planTrack(p, t)
	}
	pl.planGain(p, gains)
	pl.planTags(p)
	return p
}

// checkMaster skips an album whose audio the encoder does not take, and
// stops one whose master files are not where the library says.
func (pl *Planner) checkMaster(p *AlbumPlan) {
	for _, t := range p.Tracks {
		f := encode.Format{SampleRate: t.Track.SampleRate, BitDepth: t.Track.BitDepth, Channels: t.Track.Channels}
		if pl.Mirror.Format == config.FormatMP3 {
			if err := encode.Gate(f); err != nil && p.Skip == "" {
				p.Skip = fmt.Sprintf("%s: %v", t.Track.File, err)
			}
		}
		abs, err := pl.Master.Abs(t.Master)
		if err != nil {
			p.fail("%v", err)
			continue
		}
		if info, err := os.Lstat(abs); err != nil || !info.Mode().IsRegular() {
			p.fail("%s: master file missing; run turnip fix", t.Master)
		}
	}
}

// planArt finds the master cover the mirror's art derives from.
func (pl *Planner) planArt(p *AlbumPlan) error {
	if !pl.Mirror.Cover && !pl.Mirror.Embed {
		return nil
	}
	data, err := coverFile(pl.Master, p.Album.Path)
	if err != nil || data == nil {
		return err
	}
	p.master = data
	p.ArtKey = hashJSON([]any{artVersion, fsafe.HashBytes(data), pl.Mirror.ArtMax, pl.Mirror.Quality})
	return nil
}

// Art returns the album's mirror cover image, computing it once.
func (pl *Planner) Art(p *AlbumPlan) ([]byte, error) {
	if p.art != nil || p.master == nil {
		return p.art, nil
	}
	pol := artPolicy(pl.Mirror)
	out, err := pol.Embedded(p.master)
	if err != nil {
		return nil, err
	}
	p.art = out
	return out, nil
}

// embedKey is the art key a track's file should carry embedded.
func (pl *Planner) embedKey(p *AlbumPlan) string {
	if !pl.Mirror.Embed {
		return ""
	}
	return p.ArtKey
}

// observe stats a mirror file at rel, hashing it unless its stat matches
// the record.
func (pl *Planner) observe(r *dbq.MirrorFile, rel string) (obs, error) {
	o := obs{path: rel}
	abs, err := pl.Mirror.Root.Abs(rel)
	if err != nil {
		return o, err
	}
	info, err := os.Lstat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		o.missing = true
		return o, nil
	}
	if err != nil {
		return o, err
	}
	if !info.Mode().IsRegular() {
		return o, &fsafe.PathError{Path: rel, Reason: "not a regular file"}
	}
	o.size, o.mtime = info.Size(), info.ModTime().UnixNano()
	if rel == r.Path && o.size == r.Size && o.mtime == r.Mtime {
		o.hash, o.intact = r.Hash, true
		return o, nil
	}
	if o.hash, _, err = fsafe.Hash(abs); err != nil {
		return o, err
	}
	o.intact = o.hash == r.Hash && o.size == r.Size
	return o, nil
}

// locate observes a file at its recorded path and, when that is missing,
// at its new path, where a move that was not recorded left it.
func (pl *Planner) locate(r *dbq.MirrorFile, to string) (obs, error) {
	o, err := pl.observe(r, r.Path)
	if err != nil || !o.missing || to == "" || to == r.Path {
		return o, err
	}
	if moved, err := pl.observe(r, to); err == nil && moved.intact {
		return moved, nil
	}
	return o, nil
}

func (pl *Planner) planTrack(p *AlbumPlan, t *TrackPlan) {
	r := t.Row
	if r == nil {
		t.Encode, t.Reason = true, "new"
		return
	}
	o, err := pl.locate(r, t.To)
	if err != nil {
		p.fail("%v", err)
		return
	}
	t.obs = o
	stored, err := encode.ParseKey(r.Key)
	keyOK := err == nil && t.Key.Matches(stored)
	switch {
	case o.missing:
		t.Encode, t.Reason = true, "missing"
	case o.intact:
		t.From = o.path
		t.Record = o.path != r.Path || o.mtime != r.Mtime
		if !keyOK {
			t.Encode, t.Reason = true, keyChange(t.Key, stored)
		}
	default:
		// Changed outside turnip: if the audio is still what was written,
		// only the tags need rewriting.
		t.From = o.path
		t.Encode, t.Reason = true, "changed outside turnip"
		if abs, err := pl.Mirror.Root.Abs(o.path); err == nil && keyOK {
			if id, err := pl.frames(abs); err == nil && id == r.Frames {
				t.Encode, t.Retag = false, true
			}
		}
	}
}

// frames identifies a mirror file's audio: its MPEG frames, or its FLAC
// audio identity.
func (pl *Planner) frames(abs string) (string, error) {
	if pl.Mirror.Format == config.FormatFLAC {
		return flac.StreamMD5(abs)
	}
	return mp3.FrameHash(abs)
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

func (pl *Planner) planCover(p *AlbumPlan, r *dbq.MirrorFile, plan *Plan) {
	if p.Skip != "" || len(p.Errs) > 0 {
		return
	}
	if len(p.Tracks) == 0 || !pl.Mirror.Cover || p.ArtKey == "" {
		if r != nil {
			reason := "the album has no cover"
			switch {
			case len(p.Tracks) == 0:
				reason = "left the filter"
			case !pl.Mirror.Cover:
				reason = "cover is off"
			}
			plan.Deletes = append(plan.Deletes, &Delete{Path: r.Path, Row: r, Reason: reason, Album: p.Album.Path})
		}
		return
	}
	c := &CoverPlan{Row: r, To: path.Join(p.Dir, CoverName)}
	p.Cover = c
	if r == nil {
		c.Write = true
		return
	}
	o, err := pl.locate(r, c.To)
	if err != nil {
		p.fail("%v", err)
		return
	}
	c.obs = o
	switch {
	case o.missing:
		c.Write = true
	case !o.intact:
		c.From, c.Write = o.path, true
	default:
		c.From = o.path
		c.Record = o.path != r.Path || o.mtime != r.Mtime
		c.Write = r.Key != p.ArtKey
	}
}

// planGain decides whether ReplayGain is measured on the album's mirror
// files: when any track is encoded or lacks a measurement for the album's
// current files.
func (pl *Planner) planGain(p *AlbumPlan, gains map[int64]dbq.MirrorGain) {
	ids := make([]int64, len(p.Tracks))
	keys := make([]string, len(p.Tracks))
	for i, t := range p.Tracks {
		ids[i], keys[i] = t.Track.ID, t.Key.String()
	}
	p.AlbumKey = albumKey(ids, keys)
	if !pl.Mirror.ReplayGain {
		return
	}
	for _, t := range p.Tracks {
		g, ok := gains[t.Track.ID]
		if t.Encode || !ok || g.SettingsKey != rsgain.SettingsKey || g.AlbumKey != p.AlbumKey {
			p.Measure = true
		}
	}
	if p.Measure {
		return
	}
	for _, t := range p.Tracks {
		g := gains[t.Track.ID]
		t.Tags = withGain(meta.Tags(t.Values), rsgain.Result{TrackGain: g.TrackGain, TrackPeak: g.TrackPeak, AlbumGain: g.AlbumGain, AlbumPeak: g.AlbumPeak})
	}
}

func withGain(tags map[string][]string, r rsgain.Result) map[string][]string {
	set := func(field, v string) {
		f, _ := meta.Lookup(field)
		tags[f.Tags[0]] = []string{v}
	}
	set("rg_track_gain", rsgain.FormatGain(r.TrackGain))
	set("rg_track_peak", rsgain.FormatPeak(r.TrackPeak))
	set("rg_album_gain", rsgain.FormatGain(r.AlbumGain))
	set("rg_album_peak", rsgain.FormatPeak(r.AlbumPeak))
	return tags
}

// planTags sets each track's tags and retags files whose written tags or
// embedded art differ. While gain is to be measured, the comparison waits
// for it.
func (pl *Planner) planTags(p *AlbumPlan) {
	for _, t := range p.Tracks {
		if t.Tags == nil {
			t.Tags = meta.Tags(t.Values)
		}
		if t.Row == nil || t.Encode || p.Measure {
			continue
		}
		if t.Row.Art != pl.embedKey(p) || !sameTags(decodeTags(t.Row.Tags), t.Tags) {
			t.Retag = true
		}
	}
}

// strays adds every file in the mirror root that is not one of the
// mirror's files to the deletes. The root is managed whole.
func (pl *Planner) strays(plan *Plan) error {
	owned := map[string]bool{}
	for _, p := range plan.Albums {
		for _, t := range p.Tracks {
			if t.Row != nil {
				owned[t.Row.Path] = true
				if t.obs.intact {
					owned[t.obs.path] = true
				}
			}
		}
		if c := p.Cover; c != nil && c.Row != nil {
			owned[c.Row.Path] = true
			if c.obs.intact {
				owned[c.obs.path] = true
			}
		}
	}
	for _, d := range plan.Deletes {
		owned[d.Path] = true
	}
	root := pl.Mirror.Root.Path
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, _ := pl.Mirror.Root.Rel(p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == fsafe.StateDir {
				return filepath.SkipDir
			}
			return nil
		}
		if !owned[rel] {
			plan.Deletes = append(plan.Deletes, &Delete{Path: rel, Reason: "not from the library"})
		}
		return nil
	})
}

// albumKey identifies an album's mirror files for ReplayGain: its tracks
// and their encode keys.
func albumKey(ids []int64, keys []string) string {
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

func encodeTags(t map[string][]string) string {
	data, err := json.Marshal(t)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func decodeTags(s string) map[string][]string {
	var out map[string][]string
	_ = json.Unmarshal([]byte(s), &out)
	return out
}

func sameTags(a, b map[string][]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !slices.Equal(v, b[k]) {
			return false
		}
	}
	return true
}

// dirOf is a path's directory, "" for the root.
func dirOf(rel string) string {
	d := path.Dir(rel)
	if d == "." {
		return ""
	}
	return d
}

// coverFile reads an album's cover file: the largest image named cover
// with an image extension, or nil when there is none.
func coverFile(root fsafe.Root, dir string) ([]byte, error) {
	abs, err := root.Abs(dir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	var best []byte
	bestPixels := 0
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !art.IsImageName(name) ||
			!strings.EqualFold(strings.TrimSuffix(name, filepath.Ext(name)), art.CoverStem) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(abs, name))
		if err != nil {
			return nil, err
		}
		info, err := art.Inspect(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if px := info.Width * info.Height; px > bestPixels {
			best, bestPixels = data, px
		}
	}
	return best, nil
}
