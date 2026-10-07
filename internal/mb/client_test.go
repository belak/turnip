package mb

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"
)

// fakeClock is a clock that only moves when the limiter sleeps.
type fakeClock struct {
	now    time.Time
	sleeps []time.Duration
}

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	c.sleeps = append(c.sleeps, d)
	c.now = c.now.Add(d)
	return nil
}

func TestLimiterSpacesRequests(t *testing.T) {
	clock := &fakeClock{now: time.Unix(1000, 0)}
	l := &Limiter{Interval: time.Second, Now: clock.Now, Sleep: clock.Sleep}
	ctx := context.Background()

	assert.NoError(t, l.Wait(ctx))
	assert.NoError(t, l.Wait(ctx))
	clock.now = clock.now.Add(300 * time.Millisecond)
	assert.NoError(t, l.Wait(ctx))
	clock.now = clock.now.Add(5 * time.Second)
	assert.NoError(t, l.Wait(ctx))
	assert.Equal(t, []time.Duration{time.Second, 700 * time.Millisecond}, clock.sleeps)
}

type memCache struct {
	mu      sync.Mutex
	entries map[string]memEntry
}

type memEntry struct {
	body    []byte
	fetched time.Time
}

func (m *memCache) Get(_ context.Context, key string) ([]byte, time.Time, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[key]
	return e.body, e.fetched, ok, nil
}

func (m *memCache) Put(_ context.Context, key string, body []byte, fetched time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries[key] = memEntry{body, fetched}
	return nil
}

func TestClientCacheAndRetry(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	var hits []string
	busy := 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		assert.Equal(t, "turnip-test", r.Header.Get("User-Agent"))
		assert.Equal(t, "json", r.URL.Query().Get("fmt"))
		if busy > 0 {
			busy--
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/missing") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + id + `","title":"T","media":[{"position":1,"tracks":[{"id":"rt","position":1,"title":"A"}]}]}`))
	}))
	defer srv.Close()

	clock := &fakeClock{now: time.Unix(1000, 0)}
	cache := &memCache{entries: map[string]memEntry{}}
	c := &Client{
		BaseURL: srv.URL, UserAgent: "turnip-test", Cache: cache, MaxAge: time.Hour, Now: clock.Now,
		Limiter: &Limiter{Interval: time.Second, Now: clock.Now, Sleep: clock.Sleep},
	}
	ctx := context.Background()

	r, resp, err := c.Release(ctx, id, 0)
	assert.NoError(t, err)
	assert.False(t, resp.Cached)
	assert.Equal(t, "T", r.Title)
	assert.Equal(t, 2, len(hits), "one 503, then the response")

	// Fresh enough: served from the cache.
	clock.now = clock.now.Add(30 * time.Minute)
	_, resp, err = c.Release(ctx, id, 0)
	assert.NoError(t, err)
	assert.True(t, resp.Cached)
	assert.Equal(t, 2, len(hits))

	// A longer max age for one lookup, as refresh uses.
	clock.now = clock.now.Add(2 * time.Hour)
	_, resp, err = c.Release(ctx, id, 24*time.Hour)
	assert.NoError(t, err)
	assert.True(t, resp.Cached)

	// Expired for the default age: refetched and stored.
	_, resp, err = c.Release(ctx, id, 0)
	assert.NoError(t, err)
	assert.False(t, resp.Cached)
	assert.Equal(t, 3, len(hits))

	// NoCache always refetches.
	c.NoCache = true
	_, resp, err = c.Release(ctx, id, 0)
	assert.NoError(t, err)
	assert.False(t, resp.Cached)
	assert.Equal(t, 4, len(hits))

	_, err = c.SearchReleases(ctx, "", "")
	assert.Error(t, err)
	_, _, err = c.Release(ctx, "not-an-id", 0)
	assert.Error(t, err)

	// Every request waited its turn.
	for _, d := range clock.sleeps {
		assert.True(t, d > 0)
	}
}

func TestClientNotFound(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	_, _, err := c.Release(context.Background(), "11111111-2222-3333-4444-555555555555", 0)
	assert.IsError(t, err, ErrNotFound)
}

func TestDecodeRecordedRelease(t *testing.T) {
	data, err := os.ReadFile("testdata/release.json")
	assert.NoError(t, err)
	r, err := Decode(data)
	assert.NoError(t, err)
	assert.Equal(t, 3, r.TotalTracks())
	assert.Equal(t, "2×CD", r.Formats())
	assert.Equal(t, "Label One CAT-1", r.Labels())
	assert.Equal(t, []string{"XE", "Europe", "XE"}, r.Areas())

	name, sort, ids := Flatten(r.ArtistCredit)
	assert.Equal(t, "The Band & Guest", name)
	assert.Equal(t, "Band, The & Guest", sort)
	assert.Equal(t, 2, len(ids))

	tracks := r.Tracks()
	assert.Equal(t, 2, tracks[2].Disc)
	ms, ok := tracks[0].Track.LengthMS()
	assert.True(t, ok)
	assert.Equal(t, 400, ms)
	_, ok = tracks[2].Track.LengthMS()
	assert.False(t, ok)
	composer, composerSort := tracks[0].Track.Recording.Composers()
	assert.Equal(t, "Comp One, Comp Two", composer)
	assert.Equal(t, "One, Comp, Two, Comp", composerSort)
	assert.Equal(t, []string{"1.1 rt-1", "1.2 rt-2", "2.1 rt-3"}, r.TrackList())
}

func TestSearchQuery(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query().Get("query")
		_, _ = w.Write([]byte(`{"releases":[{"id":"a","title":"X","score":100,"track-count":2}]}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	rs, err := c.SearchReleases(context.Background(), `Say "Hi"`, "A\\B")
	assert.NoError(t, err)
	assert.Equal(t, `release:"Say \"Hi\"" AND artist:"A\\B"`, query)
	assert.Equal(t, 1, len(rs))
	assert.Equal(t, 2, rs[0].TotalTracks())
}
