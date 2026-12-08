package tag

import (
	"fmt"
	"time"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/match"
	"github.com/belak/turnip/internal/mb"
)

// MaxCandidates is how many releases the release prompt offers.
const MaxCandidates = 9

// Query returns the search the release prompt starts with: the album and
// album artist (else artist) the files' tags agree on, or "" for each
// they do not.
func Query(a *inspect.Album) (title, artist string) {
	common := func(field string) string {
		v := ""
		for i, f := range a.Files {
			s := f.Values.Get(field)
			if s == "" || (i > 0 && s != v) {
				return ""
			}
			v = s
		}
		return v
	}
	artist = common("albumartist")
	if artist == "" {
		artist = common("artist")
	}
	return common("album"), artist
}

// Candidate is one release the prompt offers.
type Candidate struct {
	Release *mb.Release
	// Line describes it: title, artist, year and country, labels, format,
	// track count, and how the durations fit.
	Line string
}

// Locals returns the album's files for matching.
func Locals(a *inspect.Album) []match.Local {
	out := make([]match.Local, len(a.Files))
	for i, f := range a.Files {
		out[i] = match.Local{Name: f.Name, Tags: f.Tags, Length: f.Audio.Length, Hint: match.ParseHint(f.Name, f.Tags, a.Disc(f.Name))}
	}
	return out
}

// NeedFull lists the search results worth looking up to check their
// durations: those with the album's track count, or one fewer (the rip
// may hold a pregap track a search result does not count), best first, at
// most MaxCandidates.
func NeedFull(a *inspect.Album, results []mb.Release) []string {
	var out []string
	for _, c := range rank(a, results, nil, 0) {
		if len(out) == MaxCandidates {
			break
		}
		if n := c.Release.TotalTracks(); n == len(a.Files) || n == len(a.Files)-1 {
			out = append(out, c.Release.ID)
		}
	}
	return out
}

// Candidates ranks search results against the album, with full holding
// the looked-up releases by ID and tolerance how far a duration may be
// from its release track's to fit, and describes the best MaxCandidates.
func Candidates(a *inspect.Album, results []mb.Release, full map[string]*mb.Release, tolerance time.Duration) []Candidate {
	var out []Candidate
	for _, c := range rank(a, results, full, tolerance) {
		if len(out) == MaxCandidates {
			break
		}
		r := c.Release
		if c.Full != nil {
			r = c.Full
		}
		fit := "durations unchecked"
		switch {
		case c.CountDiff != 0:
			fit = fmt.Sprintf("%d tracks for %d files", r.TotalTracks(), len(a.Files))
		case c.Unmapped > 0:
			fit = fmt.Sprintf("%d files match no disc and track", c.Unmapped)
		case c.Checked && c.Fits:
			fit = "durations fit"
		case c.Checked:
			fit = "durations off by " + clock(c.Distance) + " in total"
		}
		line := Header(r)
		if f := r.Formats(); f != "" {
			line += " | " + f
		}
		line += fmt.Sprintf(" | %d tracks | %s", r.TotalTracks(), fit)
		out = append(out, Candidate{Release: r, Line: line})
	}
	return out
}

func rank(a *inspect.Album, results []mb.Release, full map[string]*mb.Release, tolerance time.Duration) []*match.Candidate {
	locals := Locals(a)
	cands := make([]*match.Candidate, len(results))
	for i := range results {
		c := &match.Candidate{Release: &results[i], Full: full[results[i].ID]}
		c.Score(locals, match.Prefs{Tolerance: tolerance})
		cands[i] = c
	}
	match.Rank(cands)
	return cands
}

func clock(d time.Duration) string {
	s := int((d + time.Second/2) / time.Second)
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}
