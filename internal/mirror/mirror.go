// Package mirror is the mirror stage: it plans one album's converted copy
// in a mirror, a tree with the library's layout holding an MP3 for each
// FLAC, and a copy of each MP3, which is never encoded again. Each mirror file records the audio it came from and how it was
// encoded in two tags of its own, so planning again needs nothing but the
// files: a track whose audio and encoder settings match is moved,
// retagged, or left alone, and only new audio is encoded.
//
// Every file a mirror album directory holds that carries those tags is
// the mirror's, and so is cover.jpg; anything else is left alone. A sync
// (library.go) plans every album, and the mirror directories whose album
// is gone.
package mirror

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/lame"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tags"
)

// The tags every mirror file carries.
const (
	// SourceTag holds the audio identity of the library file the mirror
	// file was encoded from.
	SourceTag = "TURNIP_MIRROR_SOURCE"
	// EncoderTag holds the settings it was encoded with (lame.Settings),
	// or Copied for a copy of a lossy file.
	EncoderTag = "TURNIP_MIRROR_ENCODER"
)

// Copied is EncoderTag's value on a copy of a lossy library file.
const Copied = "copy"

// CoverName is the mirror's cover file, in art modes "file" and "both".
const CoverName = "cover.jpg"

// Ext is the extension of mirror files.
const Ext = ".mp3"

// Settings is one mirror's configuration.
type Settings struct {
	Name string
	Root string
	LAME []string
	// Art is where the cover goes (config.ArtEmbed and the rest), ArtMax
	// its longest side, and Quality the JPEG quality it is encoded at.
	Art     string
	ArtMax  int
	Quality int
	// Reencode encodes every file again, whatever its settings.
	Reencode bool
}

// FromConfig builds the settings of the mirror called name.
func FromConfig(name string, m config.Mirror, a config.Art) Settings {
	return Settings{Name: name, Root: m.Root, LAME: m.LAME, Art: m.Art, ArtMax: m.ArtMax, Quality: a.JPEGQuality}
}

// Encoder is the settings files are encoded with, as EncoderTag holds
// them.
func (s Settings) Encoder() string { return lame.Settings(s.LAME) }

func (s Settings) embeds() bool { return s.Art == config.ArtEmbed || s.Art == config.ArtBoth }

func (s Settings) coverFile() bool { return s.Art == config.ArtFile || s.Art == config.ArtBoth }

// Dest is a mirror album directory as read.
type Dest struct {
	Dir string
	// Files are the MP3 files directly in Dir, sorted by name.
	Files []DestFile
	// Cover is the hash of cover.jpg, "" when there is none, and
	// CoverStat its stat.
	Cover     string
	CoverStat Stat
	// Other lists the other files in Dir by name. Hidden files and
	// directories are left out.
	Other []string
}

// Stat is a file's size and modification time (in nanoseconds) when read,
// to refuse to touch a file that changed since.
type Stat struct {
	Size    int64
	ModTime int64
}

// DestFile is one MP3 in a mirror directory.
type DestFile struct {
	// Dir is the directory holding it, Name its file name, and Rel its
	// path under the mirror root, with forward slashes.
	Dir, Name, Rel string
	Tags           map[string][]string
	// Front is the hash of the one front cover it holds, "" when it holds
	// none, and Pictures how many pictures it holds.
	Front    string
	Pictures int
	Stat     Stat
}

// Source is the audio identity the file was encoded from, "" for a file
// the mirror did not write.
func (f DestFile) Source() string { return first(f.Tags[SourceTag]) }

// Encoder is the settings it was encoded with.
func (f DestFile) Encoder() string { return first(f.Tags[EncoderTag]) }

func (f DestFile) path() string { return filepath.Join(f.Dir, f.Name) }

func first(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

// Image is a cover image as the mirror writes it: a baseline JPEG no
// larger than Settings.ArtMax.
type Image struct {
	Data []byte
	// From says what it was made from, for the screen.
	From string
}

// Input is everything an album's mirror plan depends on.
type Input struct {
	Settings Settings
	// Source is the library album; nil for a mirror directory whose album
	// is gone, all of whose mirror files are removed.
	Source *inspect.Album
	// Rel is the album's path under the library root, and the mirror's,
	// with forward slashes.
	Rel  string
	Dest *Dest
	// Art holds each track's embedded cover by its file name, Cover the
	// cover file's image, and ArtErr why the cover could not be made.
	Art    map[string]*Image
	Cover  *Image
	ArtErr string
	// Elsewhere holds mirror files in directories whose album is gone, by
	// the audio identity they came from: an album the library moved,
	// whose files are moved rather than encoded again.
	Elsewhere map[string][]DestFile
}

// Job is one file to encode, or for a lossy source, to copy.
type Job struct {
	// Copy copies the source's audio rather than encoding it.
	Copy bool
	// Source is the library file's name in the source album, and To the
	// mirror file's in the mirror album.
	Source, To string
	AudioID    string
	// SourceStat is the library file's stat when read.
	SourceStat Stat
	// Change is everything written to the encoded file.
	Change tags.Change
	// Replace is set when To is a mirror file this one replaces, with
	// ReplaceStat its stat when read.
	Replace     bool
	ReplaceStat Stat
	Reason      string
}

// Move renames a mirror file to To in the plan's directory.
type Move struct {
	From string
	Stat Stat
	To   string
}

// Remove is a mirror file to delete.
type Remove struct {
	Name string
	Stat Stat
}

// Plan is one mirror album's work. Applying it removes, moves, retags,
// encodes, and writes the cover file, in that order, so a file can take
// the name of one removed or moved away.
type Plan struct {
	// Rel is the album's path under both roots, Source the library album
	// directory ("" when the album is gone), and Dir the mirror's.
	Rel, Source, Dir string
	Encoder          string
	Moves            []Move
	Remove           []Remove
	// Edits rewrite mirror files in Dir after the moves; their AudioID is
	// filled in when they are applied.
	Edits  []retag.Edit
	Encode []Job
	// Cover is cover.jpg's new content, nil when it stays as it is.
	Cover *Image
	// Claimed are the files of Input.Elsewhere the plan moves here.
	Claimed []string
	// Prune removes Dir, and the parents it leaves empty, once the files
	// are gone: a directory whose album is gone and that holds nothing
	// else.
	Prune    bool
	Errors   []string
	Warnings []string
	Screen   review.Album
}

// Changes reports whether applying the plan does anything.
func (p *Plan) Changes() bool {
	return len(p.Moves)+len(p.Remove)+len(p.Edits)+len(p.Encode) > 0 || p.Cover != nil || p.Prune
}

// Summary counts the plan's work for a line of the sync screen: "encode
// 12, move 1".
func (p *Plan) Summary() string {
	var parts []string
	for _, c := range []struct {
		n    int
		verb string
	}{{p.encodes(), "encode"}, {len(p.Encode) - p.encodes(), "copy"}, {len(p.Edits), "write"}, {len(p.Moves), "move"}, {len(p.Remove), "remove"}} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", c.verb, c.n))
		}
	}
	if p.Cover != nil {
		parts = append(parts, "cover")
	}
	return strings.Join(parts, ", ")
}

// encodes counts the files encoded; the rest of Encode are copies.
func (p *Plan) encodes() int {
	n := 0
	for _, j := range p.Encode {
		if !j.Copy {
			n++
		}
	}
	return n
}

// Name returns the mirror file name for a library file name.
func Name(src string) string { return strings.TrimSuffix(src, filepath.Ext(src)) + Ext }

// Tags returns the tags a mirror file of f holds: its stored fields, with
// the track and disc totals folded into their numbers ("3/12") as ID3
// keeps them, its ReplayGain tags, and the mirror's own two.
func Tags(f inspect.File, encoder string) map[string][]string {
	// The totals are derived fields, which Values leaves out; the mirror
	// copies them as the file holds them.
	v := f.Values.Clone()
	for _, name := range []string{"discs", "disc_tracks"} {
		field, _ := meta.Lookup(name)
		if n, ok := meta.ParseNumber(first(meta.TagValues(f.Tags, field.Tags))); ok && n > 0 {
			v.Set(name, strconv.Itoa(n))
		}
	}
	out := meta.Tags(v)
	fold := func(number, total string) {
		n, t := out[number], out[total]
		delete(out, total)
		if len(n) > 0 && len(t) > 0 {
			out[number] = []string{n[0] + "/" + t[0]}
		}
	}
	fold("TRACKNUMBER", "TRACKTOTAL")
	fold("DISCNUMBER", "DISCTOTAL")
	for k, v := range f.Tags {
		if tags.IsGain(k) {
			out[k] = slices.Clone(v)
		}
	}
	out[SourceTag] = []string{f.AudioID}
	out[EncoderTag] = []string{encoder}
	return tags.Storable(Name(f.Name), out)
}

// Hash is the hex SHA-256 of data, as Dest records the covers.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// planned is one source track and the mirror file it maps to.
type planned struct {
	f    inspect.File
	to   string
	want map[string][]string
	art  *Image
	// have is the mirror file it maps to, nil when there is none.
	have *DestFile
	// encoder is what the mirror file is made with: the plan's encoder, or
	// Copied for a lossy source.
	encoder string
	// replaces is set when a mirror file of other audio is at its name.
	replaces bool
	// encode, edit, and move say what the track needs.
	encode, move bool
	edit         *retag.Edit
	reason       string
}

// Make plans an album's mirror.
func Make(in Input) *Plan {
	s := in.Settings
	p := &Plan{Rel: in.Rel, Dir: in.Dest.Dir, Encoder: s.Encoder()}
	if in.Source != nil {
		p.Source = in.Source.Dir
	}
	if in.ArtErr != "" {
		p.Warnings = append(p.Warnings, "cover: "+in.ArtErr+"; left out")
	}

	var tracks []*planned
	if in.Source != nil {
		tracks = p.check(in)
	}
	p.leftAlone(in, tracks)
	if len(p.Errors) > 0 {
		screen(in, p, tracks)
		return p
	}

	// Map each track to the mirror file holding its audio: the one at its
	// name if there is one, else any, else one in a directory whose album
	// is gone.
	used := map[string]bool{}
	byID := map[string][]*DestFile{}
	for i := range in.Dest.Files {
		f := &in.Dest.Files[i]
		if id := f.Source(); id != "" {
			byID[id] = append(byID[id], f)
		}
	}
	for _, t := range tracks {
		for _, f := range byID[t.f.AudioID] {
			if !used[f.Name] && f.Name == t.to {
				t.have, used[f.Name] = f, true
			}
		}
	}
	for _, t := range tracks {
		for _, f := range byID[t.f.AudioID] {
			if t.have == nil && !used[f.Name] {
				t.have, used[f.Name] = f, true
			}
		}
	}
	claimed := map[string]bool{}
	for _, t := range tracks {
		if t.have != nil || s.Reencode {
			continue
		}
		for i, f := range in.Elsewhere[t.f.AudioID] {
			if !claimed[f.path()] && f.Encoder() == t.encoder {
				t.have, claimed[f.path()] = &in.Elsewhere[t.f.AudioID][i], true
				p.Claimed = append(p.Claimed, f.path())
				break
			}
		}
	}

	// Files no track keeps go first, so a new or moved file can take
	// their name.
	stale := map[string]bool{}
	for _, f := range in.Dest.Files {
		if f.Source() != "" && !used[f.Name] {
			p.Remove = append(p.Remove, Remove{Name: f.Name, Stat: f.Stat})
			stale[f.Name] = true
		}
	}
	for _, t := range tracks {
		t.replaces = stale[t.to]
	}
	for _, t := range tracks {
		p.planTrack(s, t)
	}
	p.planCover(in)
	p.Prune = in.Source == nil && len(p.Warnings) == 0
	screen(in, p, tracks)
	return p
}

// leftAlone notes what the directory holds that the mirror did not write:
// an error where a track's file goes, else a warning.
func (p *Plan) leftAlone(in Input, tracks []*planned) {
	names := map[string]bool{}
	for _, t := range tracks {
		names[t.to] = true
	}
	for _, f := range in.Dest.Files {
		switch {
		case f.Source() != "":
		case names[f.Name]:
			p.Errors = append(p.Errors, f.Name+" is in the mirror but was not made by turnip; move it away")
		default:
			p.Warnings = append(p.Warnings, f.Name+" was not made by turnip; left alone")
		}
	}
	for _, o := range in.Dest.Other {
		p.Warnings = append(p.Warnings, o+" was not made by turnip; left alone")
	}
}

// check validates the album's names and formats and returns its tracks
// with the names and tags they get. Problems go to p.Errors.
func (p *Plan) check(in Input) []*planned {
	for _, c := range strings.Split(in.Rel, "/") {
		if why := fatProblem(c); why != "" {
			p.Errors = append(p.Errors, "the album's path: "+why)
		}
	}
	var tracks []*planned
	folded := map[string]string{}
	for _, f := range in.Source.Files {
		t := &planned{f: f, to: Name(f.Name), encoder: p.Encoder}
		if inspect.IsLossy(f.Name) {
			t.encoder = Copied
		}
		t.want = Tags(f, t.encoder)
		if in.Settings.embeds() {
			t.art = in.Art[f.Name]
		}
		if why := fatProblem(t.to); why != "" {
			p.Errors = append(p.Errors, why)
		}
		key := strings.ToLower(t.to)
		if other, ok := folded[key]; ok {
			p.Errors = append(p.Errors, fmt.Sprintf("%s and %s differ only in case, which FAT file systems do not tell apart", other, t.to))
		}
		folded[key] = t.to
		format := lame.Format{SampleRate: f.Audio.SampleRate, BitDepth: f.Audio.BitDepth, Channels: f.Audio.Channels}
		if err := lame.Supported(format); err != nil && t.encoder != Copied {
			p.Errors = append(p.Errors, f.Name+": "+err.Error())
		}
		tracks = append(tracks, t)
	}
	return tracks
}

func (p *Plan) planTrack(s Settings, t *planned) {
	h := t.have
	job := Job{Copy: t.encoder == Copied, Source: t.f.Name, To: t.to, AudioID: t.f.AudioID, SourceStat: Stat{t.f.Size, t.f.ModTime}}
	switch {
	case h == nil && t.replaces:
		t.encode, t.reason = true, "audio changed"
	case h == nil:
		t.encode, t.reason = true, "new"
	case s.Reencode:
		t.encode, t.reason = true, "--reencode"
	case h.Encoder() != t.encoder:
		t.encode, t.reason = true, "settings "+h.Encoder()+" -> "+t.encoder
	}
	if t.encode {
		job.Reason = t.reason
		job.Change = tags.Change{Text: textTags(t.want), Gain: gainTags(t.want), Pictures: true, Front: picture(t.art)}
		if h != nil && h.Dir == p.Dir && h.Name == t.to {
			job.Replace, job.ReplaceStat = true, h.Stat
		} else if h != nil && h.Dir == p.Dir {
			p.Remove = append(p.Remove, Remove{Name: h.Name, Stat: h.Stat})
		}
		p.Encode = append(p.Encode, job)
		return
	}

	if h.Dir != p.Dir || h.Name != t.to {
		t.move = true
		p.Moves = append(p.Moves, Move{From: h.path(), Stat: h.Stat, To: t.to})
	}
	var c tags.Change
	if text := textTags(t.want); !tags.SameTags(text, textTags(h.Tags)) {
		c.Text = text
	}
	if gain := gainTags(t.want); !tags.SameTags(gain, gainTags(h.Tags)) {
		c.Gain = gain
	}
	wantFront, wantPictures := "", 0
	if t.art != nil {
		wantFront, wantPictures = Hash(t.art.Data), 1
	}
	if h.Front != wantFront || h.Pictures != wantPictures {
		c.Pictures, c.Front = true, picture(t.art)
	}
	if !c.Empty() {
		e := retag.Edit{Name: t.to, Size: h.Stat.Size, ModTime: h.Stat.ModTime, Change: c}
		t.edit = &e
		p.Edits = append(p.Edits, e)
	}
}

// planCover plans cover.jpg: written when the mirror keeps a cover file
// and it differs, removed when it keeps none.
func (p *Plan) planCover(in Input) {
	want := ""
	if in.Source != nil && in.Settings.coverFile() && in.Cover != nil {
		want = Hash(in.Cover.Data)
	}
	switch want {
	case in.Dest.Cover:
	case "":
		p.Remove = append(p.Remove, Remove{Name: CoverName, Stat: in.Dest.CoverStat})
	default:
		p.Cover = in.Cover
	}
}

func picture(img *Image) *tags.Picture {
	if img == nil {
		return nil
	}
	return &tags.Picture{MIME: "image/jpeg", Data: img.Data}
}

func textTags(all map[string][]string) map[string][]string {
	out := map[string][]string{}
	for k, v := range all {
		if !tags.IsGain(k) {
			out[k] = v
		}
	}
	return out
}

func gainTags(all map[string][]string) map[string][]string {
	out := map[string][]string{}
	for k, v := range all {
		if tags.IsGain(k) {
			out[k] = v
		}
	}
	return out
}

// fatProblem says why a path component cannot be written to a FAT or
// exFAT file system, as players use, or "".
func fatProblem(name string) string {
	for _, r := range name {
		if r < 0x20 || strings.ContainsRune(`"*/:<>?\|`, r) {
			return fmt.Sprintf("%q holds %q, which FAT file systems refuse", name, r)
		}
	}
	switch {
	case strings.HasSuffix(name, ".") || strings.HasSuffix(name, " "):
		return fmt.Sprintf("%q ends in a dot or space, which FAT file systems drop", name)
	case len(utf16.Encode([]rune(name))) > 255:
		return fmt.Sprintf("%q is longer than FAT file systems allow", name)
	}
	return ""
}

// screen fills p.Screen: a track line for each track, its move and
// changed tags, then what is encoded and removed, and the steps.
func screen(in Input, p *Plan, tracks []*planned) {
	s := review.Album{From: p.Dir, To: p.Dir, Errors: p.Errors, Warnings: p.Warnings}
	if in.Source != nil {
		s.Lines = append(s.Lines, "from "+in.Source.Dir+"/")
		if len(in.Source.Files) > 0 {
			v := in.Source.Files[0].Values
			s.Header = strings.Join(slices.DeleteFunc([]string{v.Get("album"), v.Get("albumartist")}, func(x string) bool { return x == "" }), " | ")
		}
	} else {
		s.Lines = append(s.Lines, "the library has no album at "+in.Rel)
	}
	s.Lines = append(s.Lines, "mirror "+in.Settings.Name+": "+p.Encoder+", cover "+artLine(in.Settings))

	if in.Source != nil && len(tracks) == len(in.Source.Files) {
		for _, i := range meta.Order(in.Source.Values(), in.Source.Names()) {
			t := tracks[i]
			rt := review.Track{From: t.to, To: t.to, Length: t.f.Audio.Length}
			if t.have != nil && t.move {
				rt.From = relTo(p.Dir, t.have)
			}
			if t.edit != nil {
				rt.Changes = changes(t.have.Tags, t.want)
			}
			s.Tracks = append(s.Tracks, rt)
		}
	}

	var encode, copies []string
	for _, j := range p.Encode {
		if j.Copy {
			copies = append(copies, j.To+" ("+j.Reason+")")
		} else {
			encode = append(encode, j.To+" ("+j.Reason+")")
		}
	}
	if len(copies) > 0 {
		s.Sections = append(s.Sections, review.Section{Title: "COPY", Lines: copies})
	}
	if len(encode) > 0 {
		s.Sections = append(s.Sections, review.Section{Title: "ENCODE", Lines: encode})
	}
	var remove []string
	for _, r := range p.Remove {
		remove = append(remove, r.Name)
	}
	if len(remove) > 0 {
		s.Sections = append(s.Sections, review.Section{Title: "REMOVE", Lines: remove})
	}
	if lines := artLines(p, tracks); len(lines) > 0 {
		s.Sections = append(s.Sections, review.Section{Title: review.ArtSection, Lines: lines})
	}
	s.Steps = p.Steps()
	p.Screen = s
}

// Steps are what applying the plan does, as the progress display names
// them.
func (p *Plan) Steps() []review.Step {
	var out []review.Step
	if n := len(p.Remove); n > 0 {
		out = append(out, review.Step{Phase: "remove", Action: retag.Files(n)})
	}
	if n := len(p.Moves); n > 0 {
		out = append(out, review.Step{Phase: "move", Action: retag.Files(n)})
	}
	if n := len(p.Edits); n > 0 {
		out = append(out, review.Step{Phase: "write", Action: retag.Files(n)})
	}
	if p.Cover != nil {
		out = append(out, review.Step{Phase: "cover", Action: CoverName})
	}
	if p.Prune {
		out = append(out, review.Step{Phase: "cleanup", Action: p.Rel + "/"})
	}
	if n := len(p.Encode) - p.encodes(); n > 0 {
		out = append(out, review.Step{Phase: "copy", Action: retag.Files(n)})
	}
	if n := p.encodes(); n > 0 {
		out = append(out, review.Step{Phase: "encode", Action: retag.Files(n)})
	}
	return out
}

// artLines describe the covers a plan writes: cover.jpg, and the covers
// retags embed or remove, by what they are made from.
func artLines(p *Plan, tracks []*planned) []string {
	var out []string
	if p.Cover != nil {
		out = append(out, CoverName+" from "+p.Cover.From)
	}
	counts := map[string]int{}
	var order []string
	for _, t := range tracks {
		if t.edit == nil || !t.edit.Change.Pictures {
			continue
		}
		line := "removed from %s"
		if t.art != nil {
			line = "embedded in %s from " + t.art.From
		}
		if counts[line] == 0 {
			order = append(order, line)
		}
		counts[line]++
	}
	for _, line := range order {
		out = append(out, fmt.Sprintf(line, retag.Files(counts[line])))
	}
	return out
}

func artLine(s Settings) string {
	switch s.Art {
	case config.ArtNone:
		return "none"
	case config.ArtFile:
		return fmt.Sprintf("%s at %dpx", CoverName, s.ArtMax)
	case config.ArtBoth:
		return fmt.Sprintf("embedded and %s at %dpx", CoverName, s.ArtMax)
	}
	return fmt.Sprintf("embedded at %dpx", s.ArtMax)
}

// relTo names a mirror file for a track line in dir: its name when it is
// there, else its path from dir.
func relTo(dir string, f *DestFile) string {
	if f.Dir == dir {
		return f.Name
	}
	rel, err := filepath.Rel(dir, f.path())
	if err != nil {
		return f.Rel
	}
	return path.Clean(filepath.ToSlash(rel))
}

// changes lists a retagged file's tags: every tag it holds or gets.
func changes(have, want map[string][]string) []review.Change {
	keys := slices.Sorted(maps.Keys(have))
	for k := range want {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var out []review.Change
	for _, k := range keys {
		c := review.Change{Tag: k, Old: have[k], New: want[k]}
		f, known := meta.ForTag(k)
		switch {
		case tags.IsGain(k):
			c.Reason = review.ReasonGain
		case k == SourceTag || k == EncoderTag:
			c.Detail = true
		case known:
			c.Detail = f.Detail
		}
		out = append(out, c)
	}
	return out
}
