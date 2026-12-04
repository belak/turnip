// Package gain is the gain stage: it plans an album's REPLAYGAIN_* tags
// from measurements kept in the cache. A measurement is keyed by the audio
// identities it covers and the rsgain settings, so it stays valid however
// the files are renamed or retagged. Planning is pure: a plan whose
// measurements are not cached lists them to take, and Executor takes
// them, stores them, and plans again.
package gain

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/rsgain"
	"github.com/belak/turnip/internal/tags"
)

// Value is one gain in dB and its linear sample peak.
type Value struct {
	Gain float64 `json:"gain"`
	Peak float64 `json:"peak"`
}

// Measurement is one cache entry: each track's value by audio identity,
// and the album's in album mode.
type Measurement struct {
	Settings string           `json:"settings"`
	Tracks   map[string]Value `json:"tracks"`
	Album    *Value           `json:"album,omitempty"`
}

// Key returns the cache key for audio measured together: a hash of the
// sorted audio identities and the settings.
func Key(ids []string, album bool) string {
	sorted := slices.Sorted(slices.Values(ids))
	sum := sha256.Sum256([]byte(rsgain.Settings(album) + "\n" + strings.Join(sorted, "\n")))
	return hex.EncodeToString(sum[:])
}

// Path is the cache entry for a key.
func Path(key string) string { return filepath.Join("gain", key+".json") }

// Input is everything a gain plan depends on.
type Input struct {
	Album *inspect.Album
	// Mode is turnip.toml's gain, "" meaning album.
	Mode intent.Mode
	// Measured holds the cached measurements, by the keys Needs lists.
	Measured map[string]Measurement
}

func (in Input) album() bool { return in.Mode != intent.ModeTrack }

// Job is a measurement to take: files (by name) measured together.
type Job struct {
	Key   string
	Files []string
	Album bool
}

// Plan is the gain stage's work for one album.
type Plan struct {
	Dir  string
	Mode intent.Mode
	// Measure lists measurements to take before the tags can be planned.
	Measure []Job
	Edits   []retag.Edit
	// Summary is the plan in one line, for fix's screen.
	Summary string
	Screen  review.Album
	// in is what the plan was made from, for Executor to plan again once
	// it has measured.
	in Input
}

// Changes reports whether applying the plan does anything.
func (p *Plan) Changes() bool { return len(p.Measure) > 0 || len(p.Edits) > 0 }

// Needs lists the cache keys the plan reads.
func Needs(in Input) []string {
	if in.album() {
		return []string{Key(ids(in.Album.Files), true)}
	}
	var out []string
	for _, f := range in.Album.Files {
		if k := Key([]string{f.AudioID}, false); !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

func ids(files []inspect.File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.AudioID
	}
	return out
}

// Make plans the gain tags.
func Make(in Input) *Plan {
	a := in.Album
	p := &Plan{Dir: a.Dir, Mode: in.Mode, in: in}
	want := make([]map[string][]string, len(a.Files))
	if in.album() {
		key := Key(ids(a.Files), true)
		m, ok := in.Measured[key]
		if !ok || m.Album == nil {
			p.Measure = []Job{{Key: key, Files: names(a.Files), Album: true}}
		} else {
			for i, f := range a.Files {
				t := m.Tracks[f.AudioID]
				want[i] = map[string][]string{
					"REPLAYGAIN_TRACK_GAIN": {rsgain.FormatGain(t.Gain)},
					"REPLAYGAIN_TRACK_PEAK": {rsgain.FormatPeak(t.Peak)},
					"REPLAYGAIN_ALBUM_GAIN": {rsgain.FormatGain(m.Album.Gain)},
					"REPLAYGAIN_ALBUM_PEAK": {rsgain.FormatPeak(m.Album.Peak)},
				}
			}
		}
	} else {
		var missing []string
		for i, f := range a.Files {
			m, ok := in.Measured[Key([]string{f.AudioID}, false)]
			t, has := m.Tracks[f.AudioID]
			if !ok || !has {
				missing = append(missing, f.Name)
				continue
			}
			want[i] = map[string][]string{
				"REPLAYGAIN_TRACK_GAIN": {rsgain.FormatGain(t.Gain)},
				"REPLAYGAIN_TRACK_PEAK": {rsgain.FormatPeak(t.Peak)},
			}
		}
		if len(missing) > 0 {
			p.Measure = []Job{{Files: missing}}
		}
	}

	if len(p.Measure) == 0 {
		for i, f := range a.Files {
			if !tags.SameTags(gainTags(f.Tags), want[i]) {
				p.Edits = append(p.Edits, retag.For(f, tags.Change{Gain: want[i]}))
			}
		}
	}
	p.Summary = summary(in, p)
	screen(in, p, want)
	return p
}

func names(files []inspect.File) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Name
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

func summary(in Input, p *Plan) string {
	mode := "album gain"
	if !in.album() {
		mode = "track gain"
	}
	switch {
	case len(p.Measure) > 0:
		n := 0
		for _, j := range p.Measure {
			n += len(j.Files)
		}
		return fmt.Sprintf("ReplayGain: will measure %s (%s)", plural(n, "track", "tracks"), mode)
	case len(p.Edits) > 0:
		return fmt.Sprintf("ReplayGain: will write %s (%s, measured before)", plural(len(p.Edits), "file", "files"), mode)
	default:
		return "ReplayGain: up to date (" + mode + ")"
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func screen(in Input, p *Plan, want []map[string][]string) {
	a := in.Album
	s := review.Album{Files: len(a.Files), From: a.Dir, To: a.Dir, Notes: []string{p.Summary}}
	if len(a.Files) > 0 {
		v := a.Files[0].Values
		s.Header = strings.Join(slices.DeleteFunc([]string{v.Get("album"), v.Get("albumartist")}, func(x string) bool { return x == "" }), " · ")
	}
	order := make([]int, len(a.Files))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(x, y int) int {
		vx, vy := a.Files[x].Values, a.Files[y].Values
		return cmp.Or(cmp.Compare(vx.Int("disc"), vy.Int("disc")), cmp.Compare(vx.Int("number"), vy.Int("number")),
			cmp.Compare(a.Files[x].Name, a.Files[y].Name))
	})
	for _, i := range order {
		f := a.Files[i]
		t := review.Track{Pos: pos(f.Values), From: f.Name, To: f.Name, Length: f.Audio.Length}
		if len(p.Measure) == 0 {
			old := gainTags(f.Tags)
			keys := slices.Sorted(maps.Keys(old))
			for k := range want[i] {
				if !slices.Contains(keys, k) {
					keys = append(keys, k)
				}
			}
			slices.Sort(keys)
			for _, k := range keys {
				c := review.Change{Tag: k, Old: old[k], New: want[i][k], Reason: review.ReasonGain}
				if len(c.New) == 0 {
					c.Reason = review.ReasonRemoved
				}
				t.Changes = append(t.Changes, c)
			}
		}
		s.Tracks = append(s.Tracks, t)
	}
	p.Screen = s
}

func pos(v meta.Values) string {
	if v.Has("number") {
		return fmt.Sprint(v.Int("number"))
	}
	return "-"
}
