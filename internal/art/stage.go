package art

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/meta"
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
	// Over, on an import's chosen image, names the rip's cover file it
	// was chosen over, so the copy's plan, which has no such file, says
	// the same.
	Over string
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
	// Import plans for an import: the target gets a cover file written
	// from the chosen image, and the rip's cover files and chosen image
	// are not copied. A rip's cover file is only a candidate, as with
	// Refresh: the largest image wins.
	Import bool
	// Rip, set when planning the import's copy, is what the plan on the
	// rip found (its Plan.Rip).
	Rip *Rip
}

// Rip is what the plan on an import's rip found, for planning the copy.
// The copy has neither the rip's images nor cause to ask the Cover Art
// Archive again, which could answer differently and make the copy's plan
// differ from the approved one.
type Rip struct {
	// Chosen is the image the rip's plan chose, nil when none.
	Chosen *Image
	// RemoteErr is why the rip's plan could not read the Cover Art
	// Archive front.
	RemoteErr string
}

// NeedsRemote reports whether the plan needs the Cover Art Archive's
// front: an album-mode album with a release and no cover file, a
// refresh, or an import's rip.
func NeedsRemote(in Input) bool {
	return in.Mode != intent.ModeTrack && in.Rip == nil && in.Release != "" &&
		(len(in.Covers) == 0 || in.Refresh || in.Import)
}

// Plan is the art stage's work for one album.
type Plan struct {
	Dir string
	// Cover is a cover file to write, by Cover.Name, and Remove an old one
	// to remove after it.
	Cover  *Image
	Remove string
	Edits  []retag.Edit
	// Chosen is the image the cover comes from, and Uses, for an import,
	// the files in the album directory art takes the cover from instead
	// of the copy: the cover files and the chosen image.
	Chosen *Image
	Uses   []string
	// RemoteErr is why the Cover Art Archive front could not be read.
	RemoteErr string
	// Lines describe the cover: its source, the cover file it becomes,
	// and what is embedded. They are the ART section of the screen, and
	// of fix's.
	Lines    []string
	Errors   []string
	Warnings []string
	Screen   review.Album
}

// CoverSteps is the step that writes the cover file, if the plan writes
// one, and removes the old one of the other format.
func (p *Plan) CoverSteps() []review.Step {
	if p.Cover == nil {
		return nil
	}
	st := review.Step{Phase: "write", Action: p.Cover.Name}
	if p.Remove != "" {
		st.Action += " (removing " + p.Remove + ")"
	}
	return []review.Step{st}
}

// Rip is what the plan found, for planning an import's copy.
func (p *Plan) Rip() *Rip { return &Rip{Chosen: p.Chosen, RemoteErr: p.RemoteErr} }

// Changes reports whether applying the plan writes anything.
func (p *Plan) Changes() bool { return p.Cover != nil || len(p.Edits) > 0 }

type candidate struct {
	img  Image
	info Info
}

// Make plans the cover file and the embedded pictures.
func Make(in Input) *Plan {
	a := in.Album
	p := &Plan{Dir: a.Dir, RemoteErr: in.RemoteErr}
	if in.Rip != nil {
		p.RemoteErr = in.Rip.RemoteErr
	}
	fail := func(format string, args ...any) { p.Errors = append(p.Errors, fmt.Sprintf(format, args...)) }
	if p.RemoteErr != "" {
		p.Warnings = append(p.Warnings, "Cover Art Archive: "+p.RemoteErr+"; choosing from the local images")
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
		screen(in, p, nil)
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
	var source, target string
	switch {
	case in.Rip != nil && in.Rip.Chosen != nil:
		info, err := Inspect(in.Rip.Chosen.Data)
		if err != nil {
			fail("cover: %v", err)
			screen(in, p, nil)
			return p
		}
		chosen = &candidate{*in.Rip.Chosen, info}
	case len(covers) == 1 && !in.Refresh && !in.Import:
		chosen = &covers[0]
		source = fmt.Sprintf("source: %s, %s", chosen.img.Name, dims(chosen.info))
		target = "target: " + chosen.img.Name + " (kept)"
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
			p.Lines = []string{"source: none (no cover file or image to make one from)"}
			screen(in, p, nil)
			return p
		}
		best := slices.MaxFunc(cands, func(x, y candidate) int {
			return cmp.Compare(x.info.Width*x.info.Height, y.info.Width*y.info.Height)
		})
		chosen = &best
		source = fmt.Sprintf("source: %s, %s", best.img.From, dims(best.info))
		if len(covers) == 1 && bytes.Equal(best.img.Data, covers[0].img.Data) {
			target = "target: " + best.img.Name + " (kept, still the largest)"
			break
		}
		name := CoverStem + Ext(best.info.Format)
		p.Cover = &Image{Name: name, From: best.img.From, Data: best.img.Data}
		target = "target: " + name
		if len(covers) == 1 {
			target += fmt.Sprintf(", replacing %s (%s)", covers[0].img.Name, dims(covers[0].info))
			if covers[0].img.Name != name {
				p.Remove = covers[0].img.Name
			}
		}
	}

	p.Chosen = &chosen.img
	if in.Import {
		name := CoverStem + Ext(chosen.info.Format)
		p.Cover, p.Remove = &Image{Name: name, From: chosen.img.From, Data: chosen.img.Data}, ""
		if len(covers) == 1 && chosen.img.Name != covers[0].img.Name {
			p.Chosen.Over = fmt.Sprintf("the rip's %s (%s)", covers[0].img.Name, dims(covers[0].info))
		}
		source = fmt.Sprintf("source: %s, %s", chosen.img.From, dims(chosen.info))
		target = "target: " + name
		if p.Chosen.Over != "" {
			target += ", replacing " + p.Chosen.Over
		}
		for _, c := range covers {
			p.Uses = append(p.Uses, c.img.Name)
		}
		if n := chosen.img.Name; n != "" && !slices.Contains(p.Uses, n) {
			p.Uses = append(p.Uses, n)
		}
	}

	embed, err := in.Policy.Embedded(chosen.img.Data)
	if err != nil {
		fail("cover: %v", err)
		p.Cover, p.Remove = nil, ""
		p.Lines = []string{source, target}
		screen(in, p, nil)
		return p
	}
	front := &tags.Picture{MIME: MIME(JPEG), Data: embed}
	for _, f := range a.Files {
		if !holds(f, embed) {
			p.Edits = append(p.Edits, retag.For(f, tags.Change{Pictures: true, Front: front}))
		}
	}
	embedded := "embedded: already in every file"
	if len(p.Edits) > 0 {
		how := "as is"
		if info, err := Inspect(embed); err == nil && !bytes.Equal(embed, chosen.img.Data) {
			how = dims(info)
		}
		embedded = fmt.Sprintf("embedded: %s, in %s", how, plural(len(p.Edits), "file", "files"))
	}
	p.Lines = []string{source, target, embedded}
	screen(in, p, embed)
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
	p.Lines = []string{"source: each file's own front (art = \"track\")", "embedded: already normalized in every file"}
	if len(p.Edits) > 0 {
		p.Lines[1] = "embedded: normalized, in " + plural(len(p.Edits), "file", "files")
	}
	screen(in, p, nil)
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
	return fmt.Sprintf("%dx%d %s", i.Width, i.Height, strings.ToUpper(string(i.Format)))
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
			kind += fmt.Sprintf(" %dx%d", img.Width, img.Height)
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
			c.New = []string{fmt.Sprintf("front %dx%d", info.Width, info.Height)}
		}
	}
	if len(c.New) == 0 && len(c.Old) == 0 {
		return nil
	}
	return []review.Change{c}
}

func screen(in Input, p *Plan, embed []byte) {
	a := in.Album
	s := review.Album{From: a.Dir, To: a.Dir, Errors: p.Errors, Warnings: p.Warnings}
	if len(a.Files) > 0 {
		v := a.Files[0].Values
		s.Header = strings.Join(slices.DeleteFunc([]string{v.Get("album"), v.Get("albumartist")}, func(x string) bool { return x == "" }), " | ")
	}
	if len(p.Lines) > 0 {
		s.Sections = append(s.Sections, review.Section{Title: review.ArtSection, Lines: p.Lines})
	}
	s.Steps = p.CoverSteps()
	if len(p.Edits) > 0 {
		s.Steps = append(s.Steps, review.Step{Phase: "write", Action: plural(len(p.Edits), "file", "files") + ": cover"})
	}
	for _, i := range meta.Order(a.Values(), a.Names()) {
		f := a.Files[i]
		t := review.Track{From: f.Name, To: f.Name, Format: inspect.Format(f.Name), Length: f.Audio.Length}
		if embed != nil {
			t.Changes = pictureChange(f, embed)
		}
		s.Tracks = append(s.Tracks, t)
	}
	p.Screen = s
}
