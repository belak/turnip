package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/belak/turnip/internal/mb"
)

// mbServer is a local MusicBrainz web service answering release lookups and
// searches in the service's JSON format, plus Cover Art Archive front
// covers.
type mbServer struct {
	mu       sync.Mutex
	releases map[string]*mb.Release
	covers   map[string][]byte
	// base is the server's URL.
	base string
	// hits lists every request.
	hits []string
}

// newMBServer starts a fake MusicBrainz service for the test and points
// turnip at it.
func newMBServer(t *testing.T) *mbServer {
	t.Helper()
	s := &mbServer{releases: map[string]*mb.Release{}, covers: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(srv.Close)
	s.base = srv.URL
	old := mbService
	mbService = &MusicBrainz{URL: srv.URL + "/ws/2", CoverArtURL: srv.URL + "/caa"}
	t.Cleanup(func() { mbService = old })
	return s
}

func (s *mbServer) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !strings.HasPrefix(r.Header.Get("User-Agent"), "turnip/") {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if rest, ok := strings.CutPrefix(r.URL.Path, "/caa/release/"); ok {
		id, image, isImage := strings.Cut(rest, "/")
		data, has := s.covers[id]
		switch {
		case isImage && has && image == "1.jpg":
			s.hits = append(s.hits, "cover "+id)
			_, _ = w.Write(data)
		case !isImage && has:
			s.hits = append(s.hits, "cover index "+id)
			_, _ = fmt.Fprintf(w, `{"images":[{"id":1,"types":["Front"],"front":true,"approved":true,"image":"%s/caa/release/%s/1.jpg"}]}`, s.base, id)
		default:
			http.NotFound(w, r)
		}
		return
	}
	if r.URL.Path == "/ws/2/release" && r.URL.Query().Get("fmt") == "json" {
		s.hits = append(s.hits, "search "+r.URL.Query().Get("query"))
		var out struct {
			Releases []mb.Release `json:"releases"`
		}
		for _, id := range slices.Sorted(maps.Keys(s.releases)) {
			rel := *s.releases[id]
			rel.TrackCount, rel.Media, rel.Score = rel.TotalTracks(), nil, 100
			out.Releases = append(out.Releases, rel)
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	id, ok := strings.CutPrefix(r.URL.Path, "/ws/2/release/")
	if !ok || r.URL.Query().Get("fmt") != "json" {
		http.NotFound(w, r)
		return
	}
	s.hits = append(s.hits, "release "+id)
	rel, ok := s.releases[id]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(rel)
}

func (s *mbServer) add(r *mb.Release) *mb.Release {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases[r.ID] = r
	return r
}

// cover sets a release's front cover in the Cover Art Archive.
func (s *mbServer) cover(id string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.covers[id] = data
}

func (s *mbServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.hits...)
}

// mbid returns test release ID n.
func mbid(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

func credit(name string) []mb.Credit {
	return []mb.Credit{{Name: name, Artist: mb.Artist{ID: "artist-" + name, Name: name, SortName: name}}}
}

// relOpts describes a fake release. Tracks are 400 ms long, as the
// generated fixtures are, titled "Track N" unless titles is set.
type relOpts struct {
	title, artist, date string
	tracks              int
	titles              []string
	// pregap adds a hidden track 0 titled "Hidden".
	pregap bool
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
	if o.tracks == 0 {
		o.tracks = 2
	}
	r := &mb.Release{
		ID: mbid(n), Title: o.title, Date: o.date, Country: "US", Status: "Official",
		ArtistCredit: credit(o.artist),
		ReleaseGroup: mb.ReleaseGroup{ID: fmt.Sprintf("10000000-0000-4000-8000-%012d", n), Title: o.title, FirstReleaseDate: "1999"},
		LabelInfo:    []mb.LabelInfo{{CatalogNumber: "CAT-" + strconv.Itoa(n)}},
	}
	m := mb.Medium{Position: 1, Format: "CD", TrackCount: o.tracks}
	for p := 1; p <= o.tracks; p++ {
		title := fmt.Sprintf("Track %d", p)
		if p <= len(o.titles) {
			title = o.titles[p-1]
		}
		length := 400
		m.Tracks = append(m.Tracks, mb.Track{
			ID: fmt.Sprintf("rt-%d-%d", n, p), Position: p, Number: strconv.Itoa(p), Title: title, Length: &length,
			ArtistCredit: credit(o.artist),
			Recording:    mb.Recording{ID: fmt.Sprintf("rec-%d-%d", n, p), Title: title},
		})
	}
	if o.pregap {
		length := 400
		m.Pregap = &mb.Track{ID: fmt.Sprintf("rt-%d-0", n), Position: 0, Number: "0", Title: "Hidden", Length: &length,
			ArtistCredit: credit(o.artist), Recording: mb.Recording{ID: fmt.Sprintf("rec-%d-0", n), Title: "Hidden"}}
	}
	r.Media = []mb.Medium{m}
	return r
}

// update changes a stored release, as an upstream edit.
func (s *mbServer) update(id string, f func(r *mb.Release)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s.releases[id])
}
