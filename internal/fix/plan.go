// Package fix makes an album's master files match the library: it reads
// the files, plans tag, art, ReplayGain, and path changes, and applies
// them through staged, verified, no-clobber writes.
package fix

import (
	"context"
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
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/rsgain"
	"github.com/belak/turnip/internal/tags"
)

// Planner plans albums in the master root.
type Planner struct {
	Root       fsafe.Root
	Renderer   *paths.Renderer
	Art        art.Policy
	ReplayGain bool
	// Others maps the folded directory of every album in the library to
	// its album ID, for collision checks.
	Others map[string]int64
}

// Plan is the work to make one album's files match the library.
type Plan struct {
	Album *catalog.Album
	// Missing is set when the album directory is gone.
	Missing bool
	// From is the album directory now, Dir where it belongs; both
	// root-relative.
	From, Dir string
	Tracks    []*TrackPlan
	// Cover is a cover file to write from embedded art, nil for none.
	Cover *Cover
	// Embed is the front cover to embed, nil for none.
	Embed     []byte
	EmbedHash string
	// Measure is set when the album needs ReplayGain measured first.
	Measure bool
	// Errs stop the album; nothing of it is written.
	Errs []string

	// src is the root the files are read from: the master, or for an
	// import, the rip's parent directory. outside is set for the latter.
	src     fsafe.Root
	outside bool
	// Label names the album directory now on the change screen.
	Label string
}

// Cover is a cover file to create in the album directory.
type Cover struct {
	Name string
	Data []byte
	// From says where the image came from, for the change screen.
	From string
}

// Source is where an album's files are read from, when not from its
// directory in the master.
type Source struct {
	// Root holds the album directory, the album's Path relative to it.
	Root fsafe.Root
	// Label names the directory on the change screen.
	Label string
	// Cover, when set, is the cover chosen for the album.
	Cover *Cover
	// Copied lists the rip's non-audio files that an import copies. Only
	// these count as its cover file.
	Copied []string
}

// TrackPlan is one track's work.
type TrackPlan struct {
	Track *catalog.Track
	// From is the file now and To where it belongs, relative to the album
	// directory.
	From, To string
	// File is the file as read.
	File  *tags.File
	Size  int64
	Mtime int64
	// Audio is the file's audio identity; AudioChanged is set when it
	// differs from the library's.
	Audio        string
	AudioChanged bool
	// Values are the track's effective values with derived fields.
	Values meta.Values
	// Tags are the tags to write, ReplayGain included unless it is to be
	// measured.
	Tags  map[string][]string
	Retag bool
}

func (p *Plan) fail(format string, args ...any) {
	p.Errs = append(p.Errs, fmt.Sprintf(format, args...))
}

// Moves reports whether the album directory moves.
func (p *Plan) Moves() bool { return p.outside || p.From != p.Dir }

// HasWork reports whether applying the plan writes anything.
func (p *Plan) HasWork() bool {
	if p.Missing || p.Moves() || p.Measure || p.Cover != nil || p.From != p.Album.Path {
		return true
	}
	for _, t := range p.Tracks {
		if t.Retag || t.From != t.To || t.AudioChanged || t.From != t.Track.File {
			return true
		}
	}
	return false
}

// Plan reads an album's files and works out what to change.
func (pl *Planner) Plan(ctx context.Context, a *catalog.Album) *Plan {
	return pl.PlanSource(ctx, a, Source{})
}

// PlanSource plans an album whose files are read from src, as import does
// for a rip outside the master. Such a plan is only shown, not applied.
func (pl *Planner) PlanSource(ctx context.Context, a *catalog.Album, src Source) *Plan {
	p := &Plan{Album: a, From: a.Path, src: pl.Root, Label: src.Label}
	if src.Root.Path != "" && src.Root.Path != pl.Root.Path {
		p.src, p.outside = src.Root, true
	}
	values := a.Values()
	rendered := pl.Renderer.Album(values, ".flac")
	for i, err := range rendered.TrackErrs {
		if err != nil {
			p.fail("%s: path: %v", a.Tracks[i].File, err)
		}
	}
	for _, err := range rendered.Errs {
		p.fail("path: %v", err)
	}
	p.Dir = rendered.Dir
	if p.Dir == "" {
		p.Dir = a.Path
	}

	if !pl.locate(ctx, p, rendered.Tracks) {
		return p
	}
	gone := 0
	for i, t := range a.Tracks {
		to := t.File
		if rendered.Tracks[i] != "" {
			to = filepath.Base(rendered.Tracks[i])
		}
		tp := &TrackPlan{Track: t, From: t.File, To: to, Values: values[i]}
		p.Tracks = append(p.Tracks, tp)
		if pl.read(ctx, p, tp) {
			gone++
		}
	}
	if gone == len(a.Tracks) {
		// Every track is gone; the directory holds only other files.
		p.Missing, p.Errs = true, nil
		return p
	}
	if len(p.Errs) > 0 {
		return p
	}
	pl.checkCollisions(p)
	pl.planArt(p, src)
	pl.planGain(p)
	for _, tp := range p.Tracks {
		tp.Tags = pl.tags(tp)
		tp.Retag = pl.needsRetag(p, tp)
	}
	return p
}

// locate finds the album directory: where the library says, or, after an
// interrupted move, at its new path. An album found in neither is missing.
// Only absence counts: a symlink, a file, or an error checking either path
// fails the album instead.
func (pl *Planner) locate(ctx context.Context, p *Plan, rendered []string) bool {
	info, err := lstat(p.src, p.From)
	switch {
	case err == nil && info.IsDir():
		return true
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		p.fail("%v", err)
		return false
	case err == nil || p.outside:
		p.fail("%s is not a directory", p.From)
		return false
	}
	if p.Dir != p.From {
		info, err := lstat(pl.Root, p.Dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			p.fail("%v", err)
			return false
		}
		if err == nil && info.IsDir() && pl.holdsTracks(ctx, p, rendered) {
			p.From = p.Dir
			return true
		}
	}
	p.Missing = true
	return false
}

// holdsTracks reports whether the desired directory holds every track of
// the album, by recorded or desired name, with its audio identity.
func (pl *Planner) holdsTracks(ctx context.Context, p *Plan, rendered []string) bool {
	for i, t := range p.Album.Tracks {
		found := false
		for _, name := range []string{t.File, filepath.Base(rendered[i])} {
			abs, err := pl.Root.Abs(path.Join(p.Dir, name))
			if err != nil {
				continue
			}
			if id, err := flac.AudioIdentity(ctx, abs); err == nil && id == t.AudioID {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// lstat stats rel inside root, refusing a symlink anywhere on the path.
func lstat(root fsafe.Root, rel string) (fs.FileInfo, error) {
	abs, err := root.Abs(rel)
	if err != nil {
		return nil, err
	}
	return os.Lstat(abs)
}

// read reads one track's file, at its recorded name or, after an
// interrupted rename, at its new or temporary name. It reports a missing
// file.
func (pl *Planner) read(ctx context.Context, p *Plan, tp *TrackPlan) (missing bool) {
	abs, err := p.src.Abs(path.Join(p.From, tp.From))
	if err != nil {
		p.fail("%v", err)
		return false
	}
	info, err := os.Lstat(abs)
	if errors.Is(err, fs.ErrNotExist) && !p.outside {
		name, ferr := pl.findMoved(ctx, p, tp)
		if ferr != nil {
			p.fail("%v", ferr)
			return false
		}
		if name != "" {
			tp.From = name
			if abs, err = p.src.Abs(path.Join(p.From, name)); err == nil {
				info, err = os.Lstat(abs)
			}
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		p.fail("%s: missing; restore it, or delete the album directory to remove the album", path.Join(p.From, tp.From))
		return true
	}
	if err != nil {
		p.fail("%v", err)
		return false
	}
	if !info.Mode().IsRegular() {
		p.fail("%s: not a regular file", path.Join(p.From, tp.From))
		return false
	}
	tp.Size, tp.Mtime = info.Size(), info.ModTime().UnixNano()
	if tp.File, err = tags.Read(abs); err != nil {
		p.fail("%v", err)
		return false
	}
	if tp.Audio, err = flac.AudioIdentity(ctx, abs); err != nil {
		p.fail("%v", err)
		return false
	}
	tp.AudioChanged = tp.Audio != tp.Track.AudioID
	if tp.AudioChanged && fsafe.IsTempName(tp.From) {
		p.fail("%s: %s does not hold this track's audio; move it aside", p.From, tp.From)
	}
	return false
}

// findMoved looks for a track's file that an interrupted rename left at
// its new name or its temporary one, by its audio identity, and returns
// that name, or "" if it is at neither. A file at the temporary name with
// other audio is an error: it is not the track, and turnip will not
// touch it.
func (pl *Planner) findMoved(ctx context.Context, p *Plan, tp *TrackPlan) (string, error) {
	temp := fsafe.TempName(tp.Track.ID, path.Ext(tp.To))
	for _, name := range []string{tp.To, temp} {
		if name == tp.From {
			continue
		}
		abs, err := p.src.Abs(path.Join(p.From, name))
		if err != nil {
			return "", err
		}
		if _, err := os.Lstat(abs); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		id, err := flac.AudioIdentity(ctx, abs)
		if err == nil && id == tp.Track.AudioID {
			return name, nil
		}
		if name == temp {
			return "", fmt.Errorf("%s: %s does not hold this track's audio; move it aside", p.From, temp)
		}
	}
	return "", nil
}

// checkCollisions refuses a destination that belongs to anything else: a
// directory that exists or another album's, or a file name already taken
// in the album directory by a file that is not one of its tracks.
func (pl *Planner) checkCollisions(p *Plan) {
	key := paths.Fold(p.Dir)
	if id, ok := pl.Others[key]; ok && id != p.Album.ID {
		p.fail("%s/ is another album's path", p.Dir)
		return
	}
	if p.outside || (p.Moves() && key != paths.Fold(p.From)) {
		abs, err := pl.Root.Abs(p.Dir)
		if err != nil {
			p.fail("%v", err)
			return
		}
		if ok, err := fsafe.Exists(abs); err != nil || ok {
			p.fail("%s/ already exists", p.Dir)
			return
		}
		// A parent component that folds to an existing name elsewhere.
		if other := foldedSibling(pl.Root, p.Dir); other != "" {
			p.fail("%s/ collides with existing %s", p.Dir, other)
			return
		}
	}

	abs, err := p.src.Abs(p.From)
	if err != nil {
		p.fail("%v", err)
		return
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		p.fail("%v", err)
		return
	}
	own := map[string]bool{}
	for _, tp := range p.Tracks {
		own[paths.Fold(tp.From)] = true
	}
	for _, tp := range p.Tracks {
		if tp.To == tp.From {
			continue
		}
		temp := fsafe.TempName(tp.Track.ID, path.Ext(tp.To))
		for _, e := range entries {
			name := paths.Fold(e.Name())
			if own[name] {
				continue
			}
			if name == paths.Fold(tp.To) {
				p.fail("%s: %s is already taken by a file that is not a track", tp.From, tp.To)
			}
			if name == paths.Fold(temp) {
				p.fail("%s: %s is in the way of the rename; move it aside", tp.From, e.Name())
			}
		}
	}
}

// foldedSibling returns an existing path that a component of dir matches
// only after case and Unicode folding, or "".
func foldedSibling(root fsafe.Root, dir string) string {
	parent := "."
	for _, part := range strings.Split(dir, "/") {
		abs, err := root.Abs(parent)
		if parent == "." {
			abs, err = root.Path, nil
		}
		if err != nil {
			return ""
		}
		entries, err := os.ReadDir(abs)
		if err != nil {
			return ""
		}
		for _, e := range entries {
			if e.Name() != part && paths.Fold(e.Name()) == paths.Fold(part) {
				return path.Join(parent, e.Name())
			}
		}
		parent = path.Join(parent, part)
	}
	return ""
}

// planArt picks the album's front cover: the one chosen for an import,
// else the largest cover.jpg or cover.png, else the largest embedded front
// cover, written out as the cover file. The embedded copy derives from it.
// An import reads only a cover file it copies.
func (pl *Planner) planArt(p *Plan, src Source) {
	keep := func(string) bool { return true }
	if p.outside {
		keep = func(name string) bool { return slices.Contains(src.Copied, name) }
	}
	var cover []byte
	if src.Cover != nil {
		p.Cover, cover = src.Cover, src.Cover.Data
	} else {
		var err error
		if cover, err = coverFile(p.src, p.From, keep); err != nil {
			p.fail("cover: %v", err)
			return
		}
	}
	if cover == nil {
		var best []byte
		bestPixels := 0
		for _, tp := range p.Tracks {
			if tp.File.Front == nil {
				continue
			}
			info, err := art.Inspect(tp.File.Front)
			if err != nil {
				continue
			}
			if px := info.Width * info.Height; px > bestPixels {
				best, bestPixels = tp.File.Front, px
			}
		}
		if best == nil {
			return
		}
		info, _ := art.Inspect(best)
		p.Cover = &Cover{Name: art.CoverStem + art.Ext(info.Format), Data: best, From: "the embedded front cover"}
		cover = best
	}
	embed, err := pl.Art.Embedded(cover)
	if err != nil {
		p.fail("cover: %v", err)
		return
	}
	p.Embed, p.EmbedHash = embed, fsafe.HashBytes(embed)
}

// CoverFile reads an album's cover file: the largest image named cover
// with an image extension, or nil when there is none.
func CoverFile(root fsafe.Root, dir string) ([]byte, error) {
	return coverFile(root, dir, func(string) bool { return true })
}

// coverFile is CoverFile over only the file names keep accepts.
func coverFile(root fsafe.Root, dir string, keep func(name string) bool) ([]byte, error) {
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
		if !e.Type().IsRegular() || !keep(name) || !art.IsImageName(name) ||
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

// planGain measures the album when any track has no ReplayGain for its
// current audio.
func (pl *Planner) planGain(p *Plan) {
	if !pl.ReplayGain {
		return
	}
	for _, tp := range p.Tracks {
		g := tp.Track.Gain
		if tp.AudioChanged || g == nil || g.SettingsKey != rsgain.SettingsKey {
			p.Measure = true
		}
	}
}

// tags returns the tags to write: the effective fields, plus stored
// ReplayGain when it is not about to be measured.
func (pl *Planner) tags(tp *TrackPlan) map[string][]string {
	out := meta.Tags(tp.Values)
	if g := tp.Track.Gain; pl.ReplayGain && g != nil && !tp.AudioChanged {
		addGain(out, rsgain.Result{TrackGain: g.TrackGain, TrackPeak: g.TrackPeak, AlbumGain: g.AlbumGain, AlbumPeak: g.AlbumPeak})
	}
	return out
}

func addGain(tags map[string][]string, r rsgain.Result) {
	set := func(field, v string) {
		f, _ := meta.Lookup(field)
		tags[f.Tags[0]] = []string{v}
	}
	set("rg_track_gain", rsgain.FormatGain(r.TrackGain))
	set("rg_track_peak", rsgain.FormatPeak(r.TrackPeak))
	set("rg_album_gain", rsgain.FormatGain(r.AlbumGain))
	set("rg_album_peak", rsgain.FormatPeak(r.AlbumPeak))
}

// needsRetag reports whether a file's tags or pictures differ from what
// it should hold. Tags differing only in ReplayGain still need a retag;
// with gain about to be measured, the comparison waits for it.
func (pl *Planner) needsRetag(p *Plan, tp *TrackPlan) bool {
	if p.Measure {
		return true
	}
	return !sameTags(tp.File.Tags, tp.Tags) || !samePictures(tp.File, p.EmbedHash)
}

func samePictures(f *tags.File, embedHash string) bool {
	if embedHash == "" {
		return len(f.Images) == 0
	}
	return len(f.Images) == 1 && f.Front != nil && fsafe.HashBytes(f.Front) == embedHash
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
