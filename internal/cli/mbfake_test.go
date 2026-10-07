package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/mb"
)

// mbServer is a local MusicBrainz web service answering with release
// JSON in the service's format: lookups by ID and one fixed search result.
type mbServer struct {
	mu       sync.Mutex
	releases map[string]*mb.Release
	search   []string
	// hits lists every request path, with the query for searches.
	hits []string
}

// newMBServer starts a fake MusicBrainz service for the test and points
// turnip at it.
func newMBServer(t *testing.T) *mbServer {
	t.Helper()
	s := &mbServer{releases: map[string]*mb.Release{}}
	srv := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(srv.Close)
	old := mbService
	mbService = &MusicBrainz{URL: srv.URL + "/ws/2"}
	t.Cleanup(func() { mbService = old })
	return s
}

func (s *mbServer) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/ws/2/")
	if r.URL.Query().Get("fmt") != "json" || !strings.HasPrefix(r.Header.Get("User-Agent"), "turnip/") {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	switch {
	case path == "release":
		s.hits = append(s.hits, "search "+r.URL.Query().Get("query"))
		var out struct {
			Releases []mb.Release `json:"releases"`
		}
		for i, id := range s.search {
			rel := *s.releases[id]
			rel.Score = 100 - i
			rel.TrackCount = rel.TotalTracks()
			rel.Media = append([]mb.Medium(nil), rel.Media...)
			for j := range rel.Media {
				rel.Media[j].TrackCount = len(rel.Media[j].Tracks)
				rel.Media[j].Tracks = nil
			}
			out.Releases = append(out.Releases, rel)
		}
		_ = json.NewEncoder(w).Encode(out)
	case strings.HasPrefix(path, "release/"):
		id := strings.TrimPrefix(path, "release/")
		s.hits = append(s.hits, "release "+id)
		rel, ok := s.releases[id]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(rel)
	default:
		http.NotFound(w, r)
	}
}

func (s *mbServer) add(r *mb.Release) *mb.Release {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases[r.ID] = r
	return r
}

// update changes a stored release, as an upstream edit.
func (s *mbServer) update(id string, f func(r *mb.Release)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s.releases[id])
}

func (s *mbServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.hits...)
}

// mbid returns test release ID n.
func mbid(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

func credit(names ...string) []mb.Credit {
	var out []mb.Credit
	for i, n := range names {
		c := mb.Credit{Name: n, Artist: mb.Artist{ID: "artist-" + n, Name: n, SortName: n}}
		if i+1 < len(names) {
			c.JoinPhrase = " & "
		}
		out = append(out, c)
	}
	return out
}

// relOpts describes a fake release. Tracks are 400 ms long, as the
// generated fixtures are, titled "Song N" by "Artist" unless titles is
// set.
type relOpts struct {
	title, artist, date, format, country string
	// discs holds the track count of each medium; default one of 2.
	discs  []int
	titles []string
	// trackArtist, when set, credits each track to it.
	trackArtist []mb.Credit
	va          bool
}

func release(n int, o relOpts) *mb.Release {
	if o.title == "" {
		o.title = "Album"
	}
	if o.artist == "" {
		o.artist = "Artist"
	}
	if o.date == "" {
		o.date = "2000"
	}
	if o.format == "" {
		o.format = "CD"
	}
	if o.country == "" {
		o.country = "US"
	}
	if o.discs == nil {
		o.discs = []int{2}
	}
	r := &mb.Release{
		ID: mbid(n), Title: o.title, Date: o.date, Country: o.country, Status: "Official",
		ArtistCredit: credit(o.artist),
		ReleaseGroup: mb.ReleaseGroup{ID: fmt.Sprintf("10000000-0000-4000-8000-%012d", n), Title: o.title, PrimaryType: "Album"},
		LabelInfo:    []mb.LabelInfo{{CatalogNumber: "CAT-" + strconv.Itoa(n)}},
	}
	if o.va {
		r.ArtistCredit = []mb.Credit{{Name: "Various Artists", Artist: mb.Artist{ID: mb.VariousArtistsID, Name: "Various Artists", SortName: "Various Artists"}}}
	}
	song := 0
	for d, count := range o.discs {
		m := mb.Medium{Position: d + 1, Format: o.format, TrackCount: count}
		for p := 1; p <= count; p++ {
			song++
			title := fmt.Sprintf("Song %d", song)
			if song <= len(o.titles) {
				title = o.titles[song-1]
			}
			length := 400
			t := mb.Track{
				ID: fmt.Sprintf("rt-%d-%d-%d", n, d+1, p), Position: p, Number: strconv.Itoa(p), Title: title, Length: &length,
				ArtistCredit: credit(o.artist),
				Recording:    mb.Recording{ID: fmt.Sprintf("rec-%d-%d-%d", n, d+1, p), Title: title},
			}
			if o.trackArtist != nil {
				t.ArtistCredit = o.trackArtist
			}
			m.Tracks = append(m.Tracks, t)
		}
		r.Media = append(r.Media, m)
	}
	return r
}

// matchingTags are the tags a file needs to agree with release(n, {}) on
// every field an in-place review asks about.
func matchingTags(n int) []string {
	return []string{"MUSICBRAINZ_ALBUMID", mbid(n), "ALBUMARTISTSORT", "Artist"}
}

// rip writes a generated album outside the master, under dir/rips/rel,
// and returns its directory and track paths relative to it.
func (e *env) rip(t *testing.T, rel string, o albumOpts) (string, []string) {
	t.Helper()
	dir := filepath.Join(e.dir, "rips", rel)
	tracks := e.albumAt(t, dir, "", o)
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real, tracks
}

// fixtureFile writes a file under a directory.
func fixtureFile(t *testing.T, dir, name, content string) {
	t.Helper()
	fixture.WriteFile(t, filepath.Join(dir, name), []byte(content))
}

func (e *env) writeJPEG(t *testing.T, path string, width int) {
	t.Helper()
	fixture.WriteJPEG(t, path, width, width)
}

// hashTree hashes every file under dir, with its mode and mtime, so a
// test can check a source was left exactly as it was.
func hashTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if info.Mode().IsRegular() {
			h, _, err := fsafe.Hash(path)
			if err != nil {
				return err
			}
			out[rel] = fmt.Sprintf("%s %v %d", h, info.Mode(), info.ModTime().UnixNano())
		} else {
			out[rel] = info.Mode().String()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
