package fix

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/editdoc"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tags"
)

// Picture pseudo-tags on the change screen.
const (
	FrontTag    = "(front cover)"
	PicturesTag = "(other pictures)"
)

// Review returns the plan as the change screen shows it.
func (p *Plan) Review() *review.Album {
	a := p.Album
	from := p.From
	if p.Label != "" {
		from = p.Label
	}
	ra := &review.Album{Header: p.header(), From: from, To: p.Dir, Missing: p.Missing}
	if p.Missing {
		ra.To = p.From
		ra.Tracks = make([]review.Track, len(a.Tracks))
		return ra
	}
	ra.Files = len(p.Tracks)
	discs := 0
	for _, tp := range p.Tracks {
		discs = max(discs, tp.Values.Int("disc"))
	}
	for _, tp := range p.Tracks {
		rt := review.Track{
			Pos:    tp.Values.Get("number"),
			From:   tp.From,
			To:     tp.To,
			Length: tp.File.Audio.Length,
			Want:   p.want(tp),
		}
		if discs > 1 {
			rt.Pos = tp.Values.Get("disc") + "-" + rt.Pos
		}
		rt.Changes = p.changes(tp)
		ra.Tracks = append(ra.Tracks, rt)
		if tp.AudioChanged {
			ra.Notes = append(ra.Notes, fmt.Sprintf("%s: audio changed since it was recorded; its ReplayGain is measured again", tp.From))
		}
	}
	if p.Cover != nil {
		ra.Notes = append(ra.Notes, fmt.Sprintf("%s: written from %s (%s)", p.Cover.Name, p.Cover.From, imageDesc(p.Cover.Data)))
	}
	if p.Measure {
		n := fmt.Sprintf("%d tracks", len(p.Tracks))
		if len(p.Tracks) == 1 {
			n = "1 track"
		}
		ra.Notes = append(ra.Notes, "ReplayGain: measured for "+n+" before writing")
	}
	return ra
}

func (p *Plan) header() string {
	a := p.Album
	var v meta.Values
	if len(a.Tracks) > 0 {
		v = a.Tracks[0].Values()
	}
	parts := []string{v.Get("album"), v.Get("albumartist")}
	if r := a.Release; r != nil {
		parts = []string{r.Title, v.Get("albumartist")}
		when := strings.TrimSpace(yearOf(r.Date) + " " + r.Country)
		parts = append(parts, when, r.Labels())
	} else {
		parts = append(parts, yearOf(v.Get("date")), "local")
	}
	var kept []string
	for _, s := range parts {
		if s != "" {
			kept = append(kept, s)
		}
	}
	return strings.Join(kept, " · ")
}

func yearOf(date string) string {
	if len(date) >= 4 {
		return date[:4]
	}
	return date
}

// want returns the release track's length, or 0.
func (p *Plan) want(tp *TrackPlan) time.Duration {
	r := p.Album.Release
	if r == nil || tp.Track.ReleaseTrackID == "" {
		return 0
	}
	for _, ref := range r.Tracks() {
		if ref.Track.ID == tp.Track.ReleaseTrackID {
			if ms, ok := ref.Track.LengthMS(); ok {
				return time.Duration(ms) * time.Millisecond
			}
		}
	}
	return 0
}

// changes lists every tag of a track, changed or not, in registry order
// and then by name, with the pictures last.
func (p *Plan) changes(tp *TrackPlan) []review.Change {
	var order []string
	seen := map[string]bool{}
	add := func(tag string) {
		if !seen[tag] {
			seen[tag] = true
			order = append(order, tag)
		}
	}
	for _, f := range meta.Fields() {
		for _, tag := range f.Tags {
			_, inOld := tp.File.Tags[tag]
			_, inNew := tp.Tags[tag]
			if inOld || inNew {
				add(tag)
			}
		}
	}
	for _, tag := range slices.Sorted(maps.Keys(tp.File.Tags)) {
		add(tag)
	}

	var out []review.Change
	for _, tag := range order {
		old, new := tp.File.Tags[tag], tp.Tags[tag]
		f, inRegistry := fieldForTag(tag)
		if p.Measure && inRegistry && f.Type == meta.Analysis {
			continue
		}
		c := review.Change{Tag: tag, Old: old, New: new}
		switch {
		case !inRegistry:
			c.Reason = review.ReasonRemoved
		case f.Type == meta.Analysis:
			c.Reason = review.ReasonGain
		case f.Derived:
			c.Reason = review.ReasonDerived
		case tp.Track.Fields[f.Name].Override:
			c.Reason = review.ReasonOverride
		case len(new) == 0:
			// Not the field's canonical tag, or a value the library lacks.
			c.Reason = review.ReasonRemoved
			if f.Tags[0] == tag && f.Stored() && len(old) > 0 {
				c.Flag = review.LostUneditableFlag
				if slices.ContainsFunc(editdoc.Fields(), func(e meta.Field) bool { return e.Name == f.Name }) {
					c.Flag = review.LostFlag
				}
			}
		default:
			c.Reason = review.ReasonMB
		}
		out = append(out, c)
	}
	return append(out, p.pictureChanges(tp.File)...)
}

func (p *Plan) pictureChanges(f *tags.File) []review.Change {
	var out []review.Change
	var old []string
	if f.Front != nil {
		old = []string{imageDesc(f.Front)}
	}
	var want []string
	if p.Embed != nil {
		want = []string{imageDesc(p.Embed)}
	}
	if f.Front != nil && p.Embed != nil && fsafe.HashBytes(f.Front) == p.EmbedHash {
		want = old
	}
	if old != nil || want != nil {
		out = append(out, review.Change{Tag: FrontTag, Old: old, New: want, Reason: review.ReasonArt})
	}
	var others []string
	for i, img := range f.Images {
		if i != f.FrontIndex {
			others = append(others, img.Type)
		}
	}
	if len(others) > 0 {
		out = append(out, review.Change{Tag: PicturesTag, Old: others, Reason: review.ReasonArt})
	}
	return out
}

func imageDesc(data []byte) string {
	info, err := art.Inspect(data)
	if err != nil {
		return fmt.Sprintf("image %s", fsafe.HashBytes(data)[:12])
	}
	return fmt.Sprintf("%d×%d %s %s", info.Width, info.Height, strings.ToUpper(info.Format), fsafe.HashBytes(data)[:8])
}

func fieldForTag(tag string) (meta.Field, bool) {
	for _, f := range meta.Fields() {
		if slices.Contains(f.Tags, tag) {
			return f, true
		}
	}
	return meta.Field{}, false
}

// TrackPath returns a track's root-relative path now.
func (p *Plan) TrackPath(tp *TrackPlan) string { return path.Join(p.From, tp.From) }
