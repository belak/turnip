package art

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tags"
)

// Image is an image the art stage considers.
type Image struct {
	// Name is the file name in the album directory, for a file.
	Name string
	// From says where it is, for the screen: the file name, "the front
	// cover in 01.flac", or "the Cover Art Archive".
	From string
	Data []byte
}

// Input is everything an art plan depends on.
type Input struct {
	Album *inspect.Album
	// Mode is turnip.toml's art, "" meaning album.
	Mode   intent.Mode
	Policy Policy
	// Covers are the cover files that exist: cover.jpg, cover.png.
	Covers []Image
	// Named are the other images in the album directory whose stem is in
	// art.cover_names.
	Named []Image
	// Release is the album's release ID, "" when it has none, and Remote
	// its Cover Art Archive front when NeedsRemote asked for it and there
	// is one.
	Release string
	Remote  *Image
	// RemoteErr is why the Cover Art Archive front could not be read, ""
	// when it was or was not needed.
	RemoteErr string
	// Refresh redoes the choice even though a cover file exists.
	Refresh bool
}

// NeedsRemote reports whether the plan needs the Cover Art Archive's
// front: an album-mode album with a release and no cover file, or a
// refresh.
func NeedsRemote(in Input) bool {
	return in.Mode != intent.ModeTrack && in.Release != "" && (len(in.Covers) == 0 || in.Refresh)
}

// Plan is the art stage's work for one album.
type Plan struct {
	Dir string
	// Cover is a cover file to write, by Cover.Name, and Remove an old one
	// to remove after it.
	Cover  *Image
	Remove string
	Edits  []retag.Edit
	// Summary is the plan in one line, for fix's screen.
	Summary  string
	Errors   []string
	Warnings []string
	Screen   review.Album
}

// Changes reports whether applying the plan writes anything.
func (p *Plan) Changes() bool { return p.Cover != nil || len(p.Edits) > 0 }

type candidate struct {
	img  Image
	info Info
}

// Make plans the cover file and the embedded pictures.
func Make(in Input) *Plan {
	a := in.Album
	p := &Plan{Dir: a.Dir}
	fail := func(format string, args ...any) { p.Errors = append(p.Errors, fmt.Sprintf(format, args...)) }
	if in.RemoteErr != "" {
		p.Warnings = append(p.Warnings, "Cover Art Archive: "+in.RemoteErr+"; choosing from the local images")
	}

	if len(in.Covers) > 1 {
		var names []string
		for _, c := range in.Covers {
			names = append(names, c.Name)
		}
		fail("%s both exist; delete one", strings.Join(names, " and "))
	}
	var covers []candidate
	for _, c := range in.Covers {
		info, err := Inspect(c.Data)
		if err != nil {
			fail("%s: %v", c.Name, err)
			continue
		}
		covers = append(covers, candidate{c, info})
	}
	if len(p.Errors) > 0 {
		p.Summary = "art: " + p.Errors[0]
		screen(in, p, "", nil)
		return p
	}

	if in.Mode == intent.ModeTrack {
		planTrack(in, p, fail)
		if len(covers) > 0 {
			p.Warnings = append(p.Warnings, covers[0].img.Name+" is ignored with art = \"track\"")
		}
		return p
	}

	var chosen *candidate
	line := ""
	switch {
	case len(covers) == 1 && !in.Refresh:
		chosen = &covers[0]
		line = fmt.Sprintf("keep %s, %s", chosen.img.Name, dims(chosen.info))
	default:
		cands := slices.Clone(covers)
		for _, img := range in.Named {
			if info, err := Inspect(img.Data); err == nil {
				cands = append(cands, candidate{img, info})
			}
		}
		for _, f := range a.Files {
			if f.Front == nil || slices.ContainsFunc(cands, func(c candidate) bool { return bytes.Equal(c.img.Data, f.Front) }) {
				continue
			}
			if info, err := Inspect(f.Front); err == nil {
				cands = append(cands, candidate{Image{From: "the front cover in " + f.Name, Data: f.Front}, info})
			}
		}
		if in.Remote != nil {
			if info, err := Inspect(in.Remote.Data); err == nil {
				cands = append(cands, candidate{*in.Remote, info})
			}
		}
		if len(cands) == 0 {
			p.Summary = "art: no cover found"
			screen(in, p, "no cover file, and no image to make one from", nil)
			return p
		}
		best := slices.MaxFunc(cands, func(x, y candidate) int {
			return cmp.Compare(x.info.Width*x.info.Height, y.info.Width*y.info.Height)
		})
		chosen = &best
		if len(covers) == 1 && bytes.Equal(best.img.Data, covers[0].img.Data) {
			line = fmt.Sprintf("keep %s, %s (still the largest)", best.img.Name, dims(best.info))
			break
		}
		name := CoverStem + Ext(best.info.Format)
		p.Cover = &Image{Name: name, From: best.img.From, Data: best.img.Data}
		line = fmt.Sprintf("%s from %s, %s, will be written", name, best.img.From, dims(best.info))
		if len(covers) == 1 {
			line = fmt.Sprintf("%s %s → %s from %s, %s", covers[0].img.Name, dims(covers[0].info), name, best.img.From, dims(best.info))
			if covers[0].img.Name != name {
				p.Remove = covers[0].img.Name
			}
		}
	}

	embed, err := in.Policy.Embedded(chosen.img.Data)
	if err != nil {
		fail("cover: %v", err)
		p.Cover, p.Remove = nil, ""
		screen(in, p, line, nil)
		return p
	}
	front := &tags.Picture{MIME: MIME(JPEG), Data: embed}
	for _, f := range a.Files {
		if !holds(f, embed) {
			p.Edits = append(p.Edits, retag.For(f, tags.Change{Pictures: true, Front: front}))
		}
	}
	switch {
	case len(p.Edits) > 0:
		p.Summary = fmt.Sprintf("art: %s; embedded in %s", line, plural(len(p.Edits), "file", "files"))
	case p.Cover != nil:
		p.Summary = "art: " + line
	default:
		p.Summary = "art: up to date (" + line + ")"
	}
	screen(in, p, line, embed)
	return p
}

// planTrack normalizes each file's own front cover.
func planTrack(in Input, p *Plan, fail func(string, ...any)) {
	wants := map[string][]byte{}
	for _, f := range in.Album.Files {
		var want []byte
		change := tags.Change{Pictures: true}
		if f.Front != nil {
			embed, err := in.Policy.Embedded(f.Front)
			if err != nil {
				fail("%s: front cover: %v", f.Name, err)
				continue
			}
			want = embed
			change.Front = &tags.Picture{MIME: MIME(JPEG), Data: embed}
		}
		wants[f.Name] = want
		if (want == nil && len(f.Images) > 0) || (want != nil && !holds(f, want)) {
			p.Edits = append(p.Edits, retag.For(f, change))
		}
	}
	p.Summary = "art: up to date (each file's own front cover)"
	if len(p.Edits) > 0 {
		p.Summary = fmt.Sprintf("art: each file keeps its own front cover; %s normalized", plural(len(p.Edits), "file", "files"))
	}
	screen(in, p, "each file keeps its own front cover (art = \"track\")", nil)
	for i := range p.Screen.Tracks {
		t := &p.Screen.Tracks[i]
		for _, f := range in.Album.Files {
			if f.Name == t.From {
				t.Changes = pictureChange(f, wants[f.Name])
			}
		}
	}
}

// holds reports whether a file's only picture is the front cover data.
func holds(f inspect.File, data []byte) bool {
	return len(f.Images) == 1 && f.Images[0].Type == tags.FrontCoverType && bytes.Equal(f.Front, data)
}

func dims(i Info) string {
	return fmt.Sprintf("%d×%d %s", i.Width, i.Height, strings.ToUpper(i.Format))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// describe lists a file's pictures for the screen.
func describe(f inspect.File) []string {
	var out []string
	for _, img := range f.Images {
		kind := strings.ToLower(strings.TrimSuffix(img.Type, " Cover"))
		if img.Width > 0 {
			kind += fmt.Sprintf(" %d×%d", img.Width, img.Height)
		}
		out = append(out, kind)
	}
	return out
}

func pictureChange(f inspect.File, want []byte) []review.Change {
	c := review.Change{Tag: "PICTURES", Old: describe(f), Reason: review.ReasonArt}
	if want != nil {
		if holds(f, want) {
			c.New = c.Old
		} else if info, err := Inspect(want); err == nil {
			c.New = []string{fmt.Sprintf("front %d×%d", info.Width, info.Height)}
		}
	}
	if len(c.New) == 0 && len(c.Old) == 0 {
		return nil
	}
	if len(c.New) == 0 {
		c.Reason = review.ReasonRemoved
	}
	return []review.Change{c}
}

func screen(in Input, p *Plan, line string, embed []byte) {
	a := in.Album
	s := review.Album{Files: len(a.Files), From: a.Dir, To: a.Dir, Errors: p.Errors, Warnings: p.Warnings}
	if len(a.Files) > 0 {
		v := a.Files[0].Values
		s.Header = strings.Join(slices.DeleteFunc([]string{v.Get("album"), v.Get("albumartist")}, func(x string) bool { return x == "" }), " · ")
	}
	if line != "" {
		s.Lines = append(s.Lines, "cover  "+line)
	}
	if p.Remove != "" {
		s.Notes = append(s.Notes, p.Remove+" will be removed")
	}
	for _, f := range a.Files {
		t := review.Track{Pos: "-", From: f.Name, To: f.Name, Length: f.Audio.Length}
		if f.Values.Has("number") {
			t.Pos = fmt.Sprint(f.Values.Int("number"))
		}
		if embed != nil {
			t.Changes = pictureChange(f, embed)
		}
		s.Tracks = append(s.Tracks, t)
	}
	slices.SortStableFunc(s.Tracks, func(x, y review.Track) int { return cmp.Compare(x.From, y.From) })
	p.Screen = s
}
