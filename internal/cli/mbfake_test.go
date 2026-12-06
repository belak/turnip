package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/belak/turnip/internal/mb"
)

// mbServer is a local MusicBrainz web service answering release lookups and
// searches in the service's JSON format, plus Cover Art Archive front
// covers. A search for rgid:ID finds that release group's releases; any
// other finds every release.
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
		group, byGroup := strings.CutPrefix(r.URL.Query().Get("query"), "rgid:")
		for _, id := range slices.Sorted(maps.Keys(s.releases)) {
			rel := *s.releases[id]
			if byGroup && rel.ReleaseGroup.ID != group {
				continue
			}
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

// update changes a stored release, as an upstream edit.
func (s *mbServer) update(id string, f func(r *mb.Release)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s.releases[id])
}
