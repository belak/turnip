// Package match maps an album's files onto a MusicBrainz release and
// ranks search candidates. It does no I/O.
package match

import (
	"cmp"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
)

// Tolerance is how far a file's duration may be from its release track's
// for a match by disc and number.
const Tolerance = 3 * time.Second

// Local is one file of the album being matched.
type Local struct {
	// Name is the file name, for display.
	Name   string
	Tags   map[string][]string
	Length time.Duration
	Hint   Hint
}

// Hint is what a file name says when the file has no title or track
// number tags. It is a matching hint; it is written only through an
// approved import.
type Hint struct {
	Title string
	// Number is the track number when HasNumber is set; 0 is a pregap
	// track.
	Number    int
	HasNumber bool
	Disc      int
}

// Empty reports whether the hint holds nothing.
func (h Hint) Empty() bool { return h == Hint{} }

var hintRes = []*regexp.Regexp{
	regexp.MustCompile(`^(?P<disc>\d+)-(?P<number>\d+)\s+(?P<title>\S.*)$`),
	regexp.MustCompile(`^(?P<number>\d+)\.\s+(?P<title>\S.*)$`),
	regexp.MustCompile(`^(?P<number>\d+)\s+-\s+(?P<title>\S.*)$`),
}

// ParseHint reads "NN. Title", "NN - Title", or "D-NN Title" from a file
// name, filling only what the tags lack: the title when there is no
// TITLE, the number when there is no TRACKNUMBER, and the disc when there
// is no DISCNUMBER. It returns an empty hint when the tags have both a
// title and a track number.
func ParseHint(name string, tags map[string][]string) Hint {
	title := tagValue(tags, "title")
	_, hasNumber := meta.ParseNumber(tagValue(tags, "number"))
	if title != "" && hasNumber {
		return Hint{}
	}
	stem := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	for _, re := range hintRes {
		m := re.FindStringSubmatch(stem)
		if m == nil {
			continue
		}
		var h Hint
		get := func(group string) string {
			if i := re.SubexpIndex(group); i >= 0 {
				return m[i]
			}
			return ""
		}
		if title == "" {
			h.Title = strings.TrimSpace(get("title"))
		}
		if !hasNumber {
			h.Number, _ = strconv.Atoi(get("number"))
			h.HasNumber = true
		}
		if d := get("disc"); d != "" && meta.ParseInt(tagValue(tags, "disc")) == 0 {
			h.Disc, _ = strconv.Atoi(d)
		}
		return h
	}
	return Hint{}
}

func tagValue(tags map[string][]string, field string) string {
	f, _ := meta.Lookup(field)
	if v := meta.TagValues(tags, f.Tags); len(v) > 0 {
		return v[0]
	}
	return ""
}

// Disc is the file's disc number for matching: the DISCNUMBER tag, a
// filename hint, or 1.
func (l Local) Disc() int {
	switch {
	case meta.ParseInt(tagValue(l.Tags, "disc")) != 0:
		return meta.ParseInt(tagValue(l.Tags, "disc"))
	case l.Hint.Disc != 0:
		return l.Hint.Disc
	default:
		return 1
	}
}

// Number is the file's track number for matching, from TRACKNUMBER or a
// filename hint, and whether it has one. 0 is a pregap track.
func (l Local) Number() (int, bool) {
	if n, ok := meta.ParseNumber(tagValue(l.Tags, "number")); ok {
		return n, true
	}
	return l.Hint.Number, l.Hint.HasNumber
}

// How a file was mapped.
const (
	ByReleaseTrack = "release-track ID"
	ByRecording    = "recording ID"
	ByPosition     = "disc, number, and duration"
	ByHand         = "chosen in review"
)

// Mapping assigns files to release tracks.
type Mapping struct {
	// Tracks holds each file's release-track ID, or "" when unmapped.
	Tracks []string
	// By says how each file was mapped.
	By []string
}

// Map maps files onto release tracks: by release-track ID, then by
// recording ID when exactly one free track has it, then by disc and
// track number with durations within Tolerance. Each release track takes
// at most one file. Files that match none are unmapped.
func Map(r *mb.Release, locals []Local) Mapping {
	m := Mapping{Tracks: make([]string, len(locals)), By: make([]string, len(locals))}
	refs := r.Tracks()
	taken := map[string]bool{}
	assign := func(i int, id, by string) {
		m.Tracks[i], m.By[i] = id, by
		taken[id] = true
	}

	for i, l := range locals {
		id := tagValue(l.Tags, "mb_releasetrackid")
		if id == "" || taken[id] {
			continue
		}
		if slices.ContainsFunc(refs, func(t mb.TrackRef) bool { return t.Track.ID == id }) {
			assign(i, id, ByReleaseTrack)
		}
	}
	for i, l := range locals {
		rec := tagValue(l.Tags, "mb_trackid")
		if m.Tracks[i] != "" || rec == "" {
			continue
		}
		var found []string
		for _, t := range refs {
			if t.Track.Recording.ID == rec && !taken[t.Track.ID] {
				found = append(found, t.Track.ID)
			}
		}
		if len(found) == 1 {
			assign(i, found[0], ByRecording)
		}
	}
	for i, l := range locals {
		n, ok := l.Number()
		if m.Tracks[i] != "" || !ok {
			continue
		}
		for _, t := range refs {
			if t.Disc != l.Disc() || t.Track.Position != n || taken[t.Track.ID] {
				continue
			}
			if ms, ok := t.Track.LengthMS(); ok && l.Length > 0 && within(l.Length, ms) {
				assign(i, t.Track.ID, ByPosition)
			}
			break
		}
	}
	return m
}

func within(d time.Duration, ms int) bool {
	diff := d - time.Duration(ms)*time.Millisecond
	return diff.Abs() <= Tolerance
}

// Unmapped lists the files without a release track.
func (m Mapping) Unmapped() []int {
	var out []int
	for i, id := range m.Tracks {
		if id == "" {
			out = append(out, i)
		}
	}
	return out
}

// Free lists the release tracks no file maps to.
func (m Mapping) Free(r *mb.Release) []mb.TrackRef {
	used := map[string]bool{}
	for _, id := range m.Tracks {
		used[id] = true
	}
	var out []mb.TrackRef
	for _, t := range r.Tracks() {
		if !used[t.Track.ID] {
			out = append(out, t)
		}
	}
	return out
}

// Prefs are the configured media and country preferences, earliest
// first. An entry may list alternatives separated by "|".
type Prefs struct {
	Media     []string
	Countries []string
}

// rank returns the index of the first preference any value matches,
// case-insensitively, or len(prefs).
func rank(prefs []string, values []string) int {
	for i, p := range prefs {
		for _, alt := range strings.Split(p, "|") {
			for _, v := range values {
				if strings.EqualFold(strings.TrimSpace(alt), v) {
					return i
				}
			}
		}
	}
	return len(prefs)
}

// Candidate is one release proposed for an album.
type Candidate struct {
	// Release is the search result or lookup; Full, when set, is the
	// looked-up release with its tracks.
	Release *mb.Release
	Full    *mb.Release
	// Source says how it was found: "release ID given", "release ID in
	// tags", or "search".
	Source string

	CountDiff int
	// Checked is set when the durations were compared: the full release
	// is known, has the files' track count, and every length is known.
	// Fits is then set when each is within Tolerance; Distance is their
	// total difference.
	Checked  bool
	Fits     bool
	Distance time.Duration
	Media    int
	Country  int
}

// Score fills in a candidate's ranking facts against the files.
func (c *Candidate) Score(locals []Local, prefs Prefs) {
	r := c.Release
	if c.Full != nil {
		r = c.Full
	}
	// A rip may or may not include each medium's pregap track.
	extra := len(locals) - r.TotalTracks()
	c.CountDiff = min(abs(extra), abs(r.TotalTracks()+r.Pregaps()-len(locals)))
	var formats []string
	if len(r.Media) > 0 {
		formats = append(formats, r.Media[0].Format)
	}
	c.Media = rank(prefs.Media, formats)
	c.Country = rank(prefs.Countries, r.Areas())
	c.Checked, c.Fits, c.Distance = false, false, 0
	if c.Full == nil || c.CountDiff != 0 {
		return
	}
	order := sortedLocals(locals)
	refs := c.Full.Tracks()
	if extra == 0 {
		refs = slices.DeleteFunc(refs, func(t mb.TrackRef) bool { return t.Track.Position == 0 })
	}
	if len(refs) != len(locals) {
		return
	}
	fits := true
	var dist time.Duration
	for i, li := range order {
		ms, ok := refs[i].Track.LengthMS()
		l := locals[li].Length
		if !ok || l == 0 {
			return
		}
		diff := (l - time.Duration(ms)*time.Millisecond).Abs()
		dist += diff
		if diff > Tolerance {
			fits = false
		}
	}
	c.Checked, c.Fits, c.Distance = true, fits, dist
}

// fitRank orders durations that fit, then unknown, then ones that do not.
func (c *Candidate) fitRank() int {
	switch {
	case c.Checked && c.Fits:
		return 0
	case !c.Checked:
		return 1
	default:
		return 2
	}
}

// sortedLocals orders files by disc and number, for comparing with a
// release's track order.
func sortedLocals(locals []Local) []int {
	order := make([]int, len(locals))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		na, _ := locals[a].Number()
		nb, _ := locals[b].Number()
		return cmp.Or(cmp.Compare(locals[a].Disc(), locals[b].Disc()), cmp.Compare(na, nb))
	})
	return order
}

// Rank orders candidates: track count, then whether durations fit
// (fitting, unchecked, not fitting), then media preference, then country
// preference, then total duration difference, then MusicBrainz's search
// score.
func Rank(cands []*Candidate) {
	slices.SortStableFunc(cands, func(a, b *Candidate) int {
		return cmp.Or(
			cmp.Compare(a.CountDiff, b.CountDiff),
			cmp.Compare(a.fitRank(), b.fitRank()),
			cmp.Compare(a.Media, b.Media),
			cmp.Compare(a.Country, b.Country),
			cmp.Compare(a.Distance, b.Distance),
			cmp.Compare(b.Release.Score, a.Release.Score),
		)
	})
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
