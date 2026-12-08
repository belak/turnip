package mb

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestClientRetry(t *testing.T) {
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
		_, _ = w.Write([]byte(`{"id":"` + id + `","title":"T","media":[{"position":1,"tracks":[{"id":"rt","position":1,"title":"A"}]}]}`))
	}))
	defer srv.Close()

	clock := &fakeClock{now: time.Unix(1000, 0)}
	c := &Client{
		BaseURL: srv.URL, UserAgent: "turnip-test",
		Limiter: &Limiter{Interval: time.Second, Now: clock.Now, Sleep: clock.Sleep},
	}
	ctx := context.Background()

	r, body, err := c.Release(ctx, id)
	assert.NoError(t, err)
	assert.Equal(t, "T", r.Title)
	assert.Contains(t, string(body), `"title":"T"`)
	assert.Equal(t, 2, len(hits), "one 503, then the response")

	_, err = c.SearchReleases(ctx, "", "")
	assert.Error(t, err)
	_, _, err = c.Release(ctx, "not-an-id")
	assert.Error(t, err)
	for _, d := range clock.sleeps {
		assert.True(t, d > 0)
	}
}

func TestCoverArt(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release/has":
			_, _ = fmt.Fprintf(w, `{"images":[{"id":"12","types":["Back"],"front":false,"approved":true,"image":"%[1]s/b.png"},
				{"id":34,"types":["Front"],"front":true,"approved":true,"image":"%[1]s/f.jpg"}]}`, srv.URL)
		case "/f.jpg":
			_, _ = w.Write([]byte("jpeg"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := &Client{CoverArtURL: srv.URL}
	images, raw, err := c.CoverArtIndex(ctx, "has")
	assert.NoError(t, err)
	assert.NotZero(t, raw)
	assert.Equal(t, 2, len(images))
	assert.Equal(t, "12", images[0].ID)
	front, ok := Front(images)
	assert.True(t, ok)
	assert.Equal(t, "34", front.ID)
	assert.Equal(t, ".jpg", front.Ext())
	data, err := c.CoverArtImage(ctx, front.Image)
	assert.NoError(t, err)
	assert.Equal(t, "jpeg", string(data))

	images, raw, err = c.CoverArtIndex(ctx, "none")
	assert.NoError(t, err)
	assert.Zero(t, images)
	assert.NotZero(t, raw, "an empty listing is cached too")
	_, ok = Front(images)
	assert.False(t, ok)
}

func TestClientNotFound(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	_, _, err := c.Release(context.Background(), "11111111-2222-3333-4444-555555555555")
	assert.IsError(t, err, ErrNotFound)
}

func TestDecodeRecordedRelease(t *testing.T) {
	data, err := os.ReadFile("testdata/release.json")
	assert.NoError(t, err)
	r, err := Decode(data)
	assert.NoError(t, err)
	assert.Equal(t, 3, r.TotalTracks())
	assert.Equal(t, "2xCD", r.Formats())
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

	rs, err = c.GroupReleases(context.Background(), "dcbb0d02-9d95-3234-8389-44e15e8e955e")
	assert.NoError(t, err)
	assert.Equal(t, "rgid:dcbb0d02-9d95-3234-8389-44e15e8e955e", query)
	assert.Equal(t, 1, len(rs))
}

// TestFlattenSpecialPurpose names a special purpose artist as credited,
// and every other artist by its own name.
func TestFlattenSpecialPurpose(t *testing.T) {
	credits := []Credit{
		{Name: "Kristin", JoinPhrase: " & ", Artist: Artist{ID: "c4e83a7a-24ba-4a5b-b9b5-8a9b9b3b0f58", Name: "Kristin Chenoweth", SortName: "Chenoweth, Kristin"}},
		{Name: "Company", Artist: Artist{ID: "a0ef7e1d-44ff-4039-9435-7d5fefdeecc9", Name: "[theatre]", SortName: "[theatre]"}},
	}
	name, sort, ids := Flatten(credits)
	assert.Equal(t, "Kristin Chenoweth & Company", name)
	assert.Equal(t, "Chenoweth, Kristin & Company", sort)
	assert.Equal(t, []string{"c4e83a7a-24ba-4a5b-b9b5-8a9b9b3b0f58", "a0ef7e1d-44ff-4039-9435-7d5fefdeecc9"}, ids)

	credits[1].Name = ""
	name, _, _ = Flatten(credits)
	assert.Equal(t, "Kristin Chenoweth & [theatre]", name, "no credited name to use")
}

func TestSplitFeatured(t *testing.T) {
	credit := func(parts ...string) []Credit {
		var out []Credit
		for i := 0; i < len(parts); i += 2 {
			out = append(out, Credit{Name: parts[i], JoinPhrase: parts[i+1]})
		}
		return out
	}
	names := func(cs []Credit) string {
		n, _, _ := Flatten(cs)
		return n
	}
	for _, c := range []struct {
		credit         []Credit
		main, featured string
	}{
		{credit("Big Giant Circles", " feat. ", "Chris Geehan", ""), "Big Giant Circles", "Chris Geehan"},
		{credit("A", " & ", "B", " ft. ", "C", " & ", "D", ""), "A & B", "C & D"},
		{credit("A", " Featuring ", "B", ""), "A", "B"},
		{credit("Idina Menzel", " duet with ", "Michael Bublé", ""), "Idina Menzel", "Michael Bublé"},
		{credit("A", " with ", "B", ""), "A with B", ""},
		{credit("A", " & ", "B", ""), "A & B", ""},
		{credit("A", ""), "A", ""},
	} {
		main, featured := SplitFeatured(c.credit)
		assert.Equal(t, c.main, names(main))
		assert.Equal(t, c.featured, names(featured))
	}
}

func TestParseRelease(t *testing.T) {
	const id = "4b6d8f2e-1c3a-4e5b-9d7f-0a1b2c3d4e5f"
	for _, c := range []struct {
		in        string
		group, ok bool
	}{
		{id, false, true},
		{"  " + id + "\n", false, true},
		{"https://musicbrainz.org/release/" + id, false, true},
		{"https://musicbrainz.org/release/" + id + "/cover-art", false, true},
		{"http://beta.musicbrainz.org/release/" + id + "?tab=x#y", false, true},
		{"musicbrainz.org/release/" + id, false, true},
		{"https://MusicBrainz.org/Release-Group/" + id, true, true},
		{"https://musicbrainz.org/release-group/" + id, true, true},
		{"https://musicbrainz.org/artist/" + id, false, false},
		{"https://example.org/release/" + id, false, false},
		{"https://musicbrainz.org/release/" + id + "x", false, false},
		{"not an id", false, false},
	} {
		got, group, ok := ParseRelease(c.in)
		assert.Equal(t, c.ok, ok, c.in)
		assert.Equal(t, c.group, group, c.in)
		if c.ok {
			assert.Equal(t, id, got, c.in)
		}
	}
}
