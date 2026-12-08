// Package mb is a small MusicBrainz web service client: release lookups and
// searches, a rate limiter, and a disposable response cache. It also
// decodes the release JSON that becomes an album's accepted snapshot.
package mb

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// VariousArtistsID is the MusicBrainz artist used for multi-artist
// releases.
const VariousArtistsID = "89ad4ac3-39f7-470e-963a-56509c546377"

var mbidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// IsMBID reports whether s is a MusicBrainz identifier.
func IsMBID(s string) bool { return mbidRe.MatchString(s) }

var releaseURLRe = regexp.MustCompile(`^(?i:(?:https?://)?(?:[a-z0-9-]+\.)*musicbrainz\.org/(release|release-group)/)([0-9a-f-]{36})(?:[/?#].*)?$`)

// ParseRelease reads a release from what a user pastes: a MusicBrainz ID,
// or a musicbrainz.org URL for a release or a release group. group is set
// for a release group's URL; a bare ID may be either.
func ParseRelease(s string) (id string, group, ok bool) {
	s = strings.TrimSpace(s)
	if IsMBID(s) {
		return s, false, true
	}
	m := releaseURLRe.FindStringSubmatch(s)
	if m == nil || !IsMBID(m[2]) {
		return "", false, false
	}
	return m[2], strings.EqualFold(m[1], "release-group"), true
}

// Release is a MusicBrainz release as returned by a lookup with
// recordings, or by a search (without tracks).
type Release struct {
	ID             string         `json:"id"`
	Title          string         `json:"title"`
	Status         string         `json:"status,omitempty"`
	Date           string         `json:"date,omitempty"`
	Country        string         `json:"country,omitempty"`
	Barcode        string         `json:"barcode,omitempty"`
	Disambiguation string         `json:"disambiguation,omitempty"`
	ArtistCredit   []Credit       `json:"artist-credit,omitempty"`
	ReleaseGroup   ReleaseGroup   `json:"release-group"`
	LabelInfo      []LabelInfo    `json:"label-info,omitempty"`
	ReleaseEvents  []ReleaseEvent `json:"release-events,omitempty"`
	Media          []Medium       `json:"media,omitempty"`
	// TrackCount and Score come with search results.
	TrackCount int `json:"track-count,omitempty"`
	Score      int `json:"score,omitempty"`
}

// Credit is one artist in an artist credit.
type Credit struct {
	// Name is the name as credited on the release.
	Name       string `json:"name"`
	JoinPhrase string `json:"joinphrase"`
	Artist     Artist `json:"artist"`
}

// Artist is a MusicBrainz artist.
type Artist struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	SortName string `json:"sort-name"`
}

// ReleaseGroup is the release's group.
type ReleaseGroup struct {
	ID               string   `json:"id"`
	Title            string   `json:"title,omitempty"`
	FirstReleaseDate string   `json:"first-release-date,omitempty"`
	PrimaryType      string   `json:"primary-type,omitempty"`
	SecondaryTypes   []string `json:"secondary-types,omitempty"`
}

// LabelInfo is a label and catalog number.
type LabelInfo struct {
	CatalogNumber string `json:"catalog-number"`
	Label         *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"label"`
}

// ReleaseEvent is a release date in an area.
type ReleaseEvent struct {
	Date string `json:"date"`
	Area *struct {
		Name  string   `json:"name"`
		Codes []string `json:"iso-3166-1-codes"`
	} `json:"area"`
}

// Medium is one disc or other medium.
type Medium struct {
	Position   int     `json:"position"`
	Format     string  `json:"format"`
	Title      string  `json:"title,omitempty"`
	TrackCount int     `json:"track-count"`
	Tracks     []Track `json:"tracks,omitempty"`
	// Pregap is the hidden track before track 1, at position 0, when
	// the medium has one. TrackCount does not count it.
	Pregap *Track `json:"pregap,omitempty"`
}

// Track is a release track.
type Track struct {
	// ID is the release-track ID.
	ID           string    `json:"id"`
	Position     int       `json:"position"`
	Number       string    `json:"number,omitempty"`
	Title        string    `json:"title"`
	Length       *int      `json:"length"`
	ArtistCredit []Credit  `json:"artist-credit,omitempty"`
	Recording    Recording `json:"recording"`
}

// Recording is the recording a track points to.
type Recording struct {
	ID        string     `json:"id"`
	Title     string     `json:"title,omitempty"`
	Length    *int       `json:"length"`
	Relations []Relation `json:"relations,omitempty"`
}

// Relation is a relationship to a work or an artist.
type Relation struct {
	Type       string  `json:"type"`
	TargetType string  `json:"target-type"`
	Work       *Work   `json:"work,omitempty"`
	Artist     *Artist `json:"artist,omitempty"`
}

// Work is a musical work.
type Work struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Relations []Relation `json:"relations,omitempty"`
}

// Decode reads release JSON.
func Decode(data []byte) (*Release, error) {
	var r Release
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("decode MusicBrainz release: %w", err)
	}
	if r.ID == "" {
		return nil, fmt.Errorf("decode MusicBrainz release: no id")
	}
	return &r, nil
}

// TrackRef is one release track with its medium position.
type TrackRef struct {
	Disc  int
	Track *Track
}

// Tracks lists every track in medium and track order, each medium's
// pregap track first.
func (r *Release) Tracks() []TrackRef {
	var out []TrackRef
	for mi := range r.Media {
		m := &r.Media[mi]
		if m.Pregap != nil {
			out = append(out, TrackRef{Disc: m.Position, Track: m.Pregap})
		}
		for ti := range m.Tracks {
			out = append(out, TrackRef{Disc: m.Position, Track: &m.Tracks[ti]})
		}
	}
	return out
}

// Pregaps is the number of media with a pregap track, which TotalTracks
// leaves out.
func (r *Release) Pregaps() int {
	n := 0
	for _, m := range r.Media {
		if m.Pregap != nil {
			n++
		}
	}
	return n
}

// TotalTracks is the number of tracks on every medium, pregap tracks not
// included.
func (r *Release) TotalTracks() int {
	if r.TrackCount > 0 && len(r.Media) == 0 {
		return r.TrackCount
	}
	n := 0
	for _, m := range r.Media {
		if len(m.Tracks) > 0 {
			n += len(m.Tracks)
		} else {
			n += m.TrackCount
		}
	}
	if n == 0 {
		return r.TrackCount
	}
	return n
}

// LengthMS returns a track's length in milliseconds, from the track or its
// recording, and false when MusicBrainz has none.
func (t *Track) LengthMS() (int, bool) {
	switch {
	case t.Length != nil && *t.Length > 0:
		return *t.Length, true
	case t.Recording.Length != nil && *t.Recording.Length > 0:
		return *t.Recording.Length, true
	default:
		return 0, false
	}
}

// featJoins are the join phrases that introduce featured artists. A duet
// counts; plain "with" does not, since it also joins equal billings.
var featJoins = []string{"feat.", "feat", "ft.", "ft", "featuring", "duet with"}

// SplitFeatured splits an artist credit at its first featuring join
// phrase ("A feat. B"): the main artists, without that phrase, and the
// featured ones. featured is empty when the credit has none.
func SplitFeatured(credits []Credit) (main, featured []Credit) {
	for i := 1; i < len(credits); i++ {
		if slices.Contains(featJoins, strings.ToLower(strings.TrimSpace(credits[i-1].JoinPhrase))) {
			main = slices.Clone(credits[:i])
			main[i-1].JoinPhrase = ""
			return main, credits[i:]
		}
	}
	return credits, nil
}

// specialPurpose are MusicBrainz's special purpose artists, whose own
// names ("[theatre]") are placeholders: a credit names them as the release
// printed them ("Company"). Various Artists is not one of them here, since
// its own name is the one compilations are filed under.
var specialPurpose = map[string]bool{
	"66ea0139-149f-4a0c-8fbf-5ea9ec4a6e49": true, // [Disney]
	"f731ccc4-e22a-43af-a747-64213329e088": true, // [anonymous]
	"90068d37-bae7-4292-be4a-704c145bd616": true, // [church chimes]
	"33cf029c-63b0-41a0-9855-be2a3665fb3b": true, // [data]
	"314e1c25-dde7-4e4d-b2f4-0a7b9f7c56dc": true, // [dialogue]
	"80a8851f-444c-4539-892b-ad2a49292aa9": true, // [language instruction]
	"eec63d3c-3b81-4ad4-b1e4-7c147d4d2b61": true, // [no artist]
	"a0ef7e1d-44ff-4039-9435-7d5fefdeecc9": true, // [theatre]
	"9be7f096-97ec-4615-8957-8d40b5dcbc41": true, // [traditional]
	"459a4aa6-b6b7-4c89-a42b-03acddbe1f80": true, // [unknown animal]
	"125ec42a-7229-4250-afc5-e057484327fe": true, // [unknown]
}

// Flatten joins an artist credit the way beets did: each artist's own
// name (not the credited name) followed by its join phrase, except that a
// special purpose artist takes its credited name. It also returns the sort
// names joined the same way and the artist IDs.
func Flatten(credits []Credit) (name, sort string, ids []string) {
	var n, s strings.Builder
	for _, c := range credits {
		artist := c.Artist.Name
		sortName := c.Artist.SortName
		if artist == "" || specialPurpose[c.Artist.ID] && c.Name != "" {
			artist, sortName = c.Name, c.Name
		}
		if sortName == "" {
			sortName = artist
		}
		n.WriteString(artist + c.JoinPhrase)
		s.WriteString(sortName + c.JoinPhrase)
		if c.Artist.ID != "" {
			ids = append(ids, c.Artist.ID)
		}
	}
	return n.String(), s.String(), ids
}

// IsVariousArtists reports whether a credit is led by Various Artists.
func IsVariousArtists(credits []Credit) bool {
	return len(credits) > 0 && credits[0].Artist.ID == VariousArtistsID
}

// Composers returns the composers of a recording's works, joined with
// ", " as beets did, and their sort names. A composer of several works,
// as in a medley, is listed once.
func (rec *Recording) Composers() (names, sorts string) {
	var ns, ss []string
	seen := map[string]bool{}
	for _, rel := range rec.Relations {
		if rel.Type != "performance" || rel.Work == nil {
			continue
		}
		for _, wr := range rel.Work.Relations {
			if wr.Type != "composer" || wr.Artist == nil {
				continue
			}
			key := wr.Artist.ID
			if key == "" {
				key = wr.Artist.Name
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			ns = append(ns, wr.Artist.Name)
			sort := wr.Artist.SortName
			if sort == "" {
				sort = wr.Artist.Name
			}
			ss = append(ss, sort)
		}
	}
	return strings.Join(ns, ", "), strings.Join(ss, ", ")
}

// Formats summarizes the media, such as "2xCD" or "CD + DVD".
func (r *Release) Formats() string {
	var parts []string
	counts := map[string]int{}
	for _, m := range r.Media {
		f := m.Format
		if f == "" {
			f = "(unknown)"
		}
		if counts[f] == 0 {
			parts = append(parts, f)
		}
		counts[f]++
	}
	for i, f := range parts {
		if counts[f] > 1 {
			parts[i] = fmt.Sprintf("%dx%s", counts[f], f)
		}
	}
	return strings.Join(parts, " + ")
}

// Labels lists "label catno" pairs.
func (r *Release) Labels() string {
	var parts []string
	for _, li := range r.LabelInfo {
		var p []string
		if li.Label != nil && li.Label.Name != "" {
			p = append(p, li.Label.Name)
		}
		if li.CatalogNumber != "" {
			p = append(p, li.CatalogNumber)
		}
		if len(p) > 0 {
			parts = append(parts, strings.Join(p, " "))
		}
	}
	return strings.Join(parts, ", ")
}

// Areas returns the release country and the names and codes of its
// release-event areas, for country preferences.
func (r *Release) Areas() []string {
	var out []string
	if r.Country != "" {
		out = append(out, r.Country)
	}
	for _, ev := range r.ReleaseEvents {
		if ev.Area == nil {
			continue
		}
		if ev.Area.Name != "" {
			out = append(out, ev.Area.Name)
		}
		out = append(out, ev.Area.Codes...)
	}
	return out
}
