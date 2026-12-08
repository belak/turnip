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

var hintRes = []*regexp.Regexp{
	regexp.MustCompile(`^(?P<disc>\d+)-(?P<number>\d+)\s+(?P<title>\S.*)$`),
	regexp.MustCompile(`^(?P<number>\d+)\.\s+(?P<title>\S.*)$`),
	regexp.MustCompile(`^(?P<number>\d+)\s+-\s+(?P<title>\S.*)$`),
}

// ParseHint reads "NN. Title", "NN - Title", or "D-NN Title" from a file
// name, filling only what the tags lack: the title when there is no
// TITLE, the number when there is no TRACKNUMBER, and the disc when there
// is no DISCNUMBER. disc is the disc the file's folder gives, 0 for none,
// and comes before the name's.
func ParseHint(name string, tags map[string][]string, disc int) Hint {
	var folder Hint
	noDisc := meta.ParseInt(tagValue(tags, "disc")) == 0
	if noDisc {
		folder.Disc = disc
	}
	title := tagValue(tags, "title")
	_, hasNumber := meta.ParseNumber(tagValue(tags, "number"))
	if title != "" && hasNumber {
		return folder
	}
	stem := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	for _, re := range hintRes {
		m := re.FindStringSubmatch(stem)
		if m == nil {
			continue
		}
		h := folder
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
		if d := get("disc"); d != "" && noDisc && h.Disc == 0 {
			h.Disc, _ = strconv.Atoi(d)
		}
		return h
	}
	return folder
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

// Map maps files onto release tracks and returns each file's
// release-track ID, or "" when unmapped: by release-track ID, then by
// recording ID when exactly one free track has it, then by disc and
// track number, whatever the durations. Each release track takes at most
// one file.
func Map(r *mb.Release, locals []Local) []string {
	ids := make([]string, len(locals))
	refs := r.Tracks()
	taken := map[string]bool{}
	assign := func(i int, id string) {
		ids[i] = id
		taken[id] = true
	}

	for i, l := range locals {
		id := tagValue(l.Tags, "mb_releasetrackid")
		if id == "" || taken[id] {
			continue
		}
		if slices.ContainsFunc(refs, func(t mb.TrackRef) bool { return t.Track.ID == id }) {
			assign(i, id)
		}
	}
	for i, l := range locals {
		rec := tagValue(l.Tags, "mb_trackid")
		if ids[i] != "" || rec == "" {
			continue
		}
		var found []string
		for _, t := range refs {
			if t.Track.Recording.ID == rec && !taken[t.Track.ID] {
				found = append(found, t.Track.ID)
			}
		}
		if len(found) == 1 {
			assign(i, found[0])
		}
	}
	for i, l := range locals {
		n, ok := l.Number()
		if ids[i] != "" || !ok {
			continue
		}
		for _, t := range refs {
			if t.Disc == l.Disc() && t.Track.Position == n && !taken[t.Track.ID] {
				assign(i, t.Track.ID)
				break
			}
		}
	}
	return ids
}

// Prefs are the configured media and country preferences, earliest
// first, and how far a file's duration may be from its release track's
// for a candidate's durations to fit. An entry may list alternatives
// separated by "|".
type Prefs struct {
	Media     []string
	Countries []string
	Tolerance time.Duration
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

	CountDiff int
	// Unmapped counts the files Map leaves without a track on the full
	// release, when it has the files' track count.
	Unmapped int
	// Checked is set when the durations were compared: the full release
	// is known, has the files' track count, Map gives every file a track,
	// and every length is known. Fits is then set when each is within
	// Prefs.Tolerance; Distance is their total difference.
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
	c.Unmapped, c.Checked, c.Fits, c.Distance = 0, false, false, 0
	if c.Full == nil || c.CountDiff != 0 {
		return
	}
	// Compare the pairs tagging will use, so a release whose discs split
	// the tracks differently from the files' does not seem to fit.
	tracks := map[string]*mb.Track{}
	for _, t := range c.Full.Tracks() {
		tracks[t.Track.ID] = t.Track
	}
	known := true
	var gaps []time.Duration
	for i, id := range Map(c.Full, locals) {
		if id == "" {
			c.Unmapped++
			continue
		}
		ms, ok := tracks[id].LengthMS()
		if !ok || locals[i].Length == 0 {
			known = false
		}
		gaps = append(gaps, (locals[i].Length - time.Duration(ms)*time.Millisecond).Abs())
	}
	if c.Unmapped > 0 || !known {
		return
	}
	fits := true
	var dist time.Duration
	for _, gap := range gaps {
		dist += gap
		if gap > prefs.Tolerance {
			fits = false
		}
	}
	c.Checked, c.Fits, c.Distance = true, fits, dist
}

// fitRank orders durations that fit, then unknown, then ones that do not
// or files that map to no track.
func (c *Candidate) fitRank() int {
	switch {
	case c.Checked && c.Fits:
		return 0
	case !c.Checked && c.Unmapped == 0:
		return 1
	default:
		return 2
	}
}

// Rank orders candidates: track count, then whether durations fit
// (fitting, unchecked, not fitting or leaving files unmapped), then media preference, then country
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
