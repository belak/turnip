package mb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultURL is the MusicBrainz web service root.
const DefaultURL = "https://musicbrainz.org/ws/2"

// Interval is the documented rate limit of the public service: one request
// per second.
const Interval = time.Second

// releaseInc is what a release lookup includes: tracks, artist credits,
// labels, the release group, and the works and their composers.
const releaseInc = "artist-credits+labels+recordings+release-groups+media+recording-level-rels+work-rels+work-level-rels+artist-rels"

// SearchLimit is how many releases a search asks for.
const SearchLimit = 25

// retries bounds how often a rate-limited (503) request is retried.
const retries = 3

// ErrNotFound is returned for a release MusicBrainz does not have.
var ErrNotFound = errors.New("not found on MusicBrainz")

// Cache stores raw responses. It is disposable: losing it only costs
// refetching.
type Cache interface {
	Get(ctx context.Context, key string) (body []byte, fetched time.Time, ok bool, err error)
	Put(ctx context.Context, key string, body []byte, fetched time.Time) error
}

// Client talks to the MusicBrainz web service. Requests are serialized by
// the limiter.
type Client struct {
	BaseURL   string
	HTTP      *http.Client
	UserAgent string
	Limiter   *Limiter
	// Cache, when set, serves responses younger than MaxAge and stores
	// every response fetched.
	Cache  Cache
	MaxAge time.Duration
	// NoCache refetches every request, still storing the responses.
	NoCache bool
	Now     func() time.Time
}

// Response is a raw response body and when it was fetched.
type Response struct {
	Body      []byte
	FetchedAt time.Time
	// Cached is set when the body came from the cache.
	Cached bool
}

// ReleaseKey is the cache key of a release lookup.
func ReleaseKey(id string) string {
	return "release/" + id + "?inc=" + releaseInc
}

// Release looks up a release by ID, with its tracks. maxAge, when
// non-zero, overrides the client's MaxAge for this lookup.
func (c *Client) Release(ctx context.Context, id string, maxAge time.Duration) (*Release, Response, error) {
	if !IsMBID(id) {
		return nil, Response{}, fmt.Errorf("%q is not a MusicBrainz release ID", id)
	}
	resp, err := c.get(ctx, ReleaseKey(id), maxAge)
	if err != nil {
		return nil, resp, err
	}
	r, err := Decode(resp.Body)
	return r, resp, err
}

// SearchReleases searches releases by title and artist.
func (c *Client) SearchReleases(ctx context.Context, title, artist string) ([]Release, error) {
	var terms []string
	if title != "" {
		terms = append(terms, "release:"+phrase(title))
	}
	if artist != "" {
		terms = append(terms, "artist:"+phrase(artist))
	}
	if len(terms) == 0 {
		return nil, errors.New("nothing to search for: no album title or artist")
	}
	q := url.Values{}
	q.Set("query", strings.Join(terms, " AND "))
	q.Set("limit", strconv.Itoa(SearchLimit))
	resp, err := c.get(ctx, "release?"+q.Encode(), 0)
	if err != nil {
		return nil, err
	}
	return DecodeSearch(resp.Body)
}

// DecodeSearch reads a release search response.
func DecodeSearch(data []byte) ([]Release, error) {
	var out struct {
		Releases []Release `json:"releases"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode MusicBrainz search: %w", err)
	}
	return out.Releases, nil
}

// phrase quotes a Lucene phrase.
func phrase(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// get returns the response for key, a path and query below the service
// root, from the cache when allowed.
func (c *Client) get(ctx context.Context, key string, maxAge time.Duration) (Response, error) {
	if maxAge == 0 {
		maxAge = c.MaxAge
	}
	if c.Cache != nil && !c.NoCache && maxAge > 0 {
		body, fetched, ok, err := c.Cache.Get(ctx, key)
		if err != nil {
			return Response{}, err
		}
		if ok && c.now().Sub(fetched) < maxAge {
			return Response{Body: body, FetchedAt: fetched, Cached: true}, nil
		}
	}

	body, err := c.fetch(ctx, key)
	if err != nil {
		return Response{}, err
	}
	resp := Response{Body: body, FetchedAt: c.now()}
	if c.Cache != nil {
		if err := c.Cache.Put(context.WithoutCancel(ctx), key, body, resp.FetchedAt); err != nil {
			return resp, err
		}
	}
	return resp, nil
}

func (c *Client) fetch(ctx context.Context, key string) ([]byte, error) {
	base := c.BaseURL
	if base == "" {
		base = DefaultURL
	}
	sep := "?"
	if strings.Contains(key, "?") {
		sep = "&"
	}
	u := strings.TrimSuffix(base, "/") + "/" + key + sep + "fmt=json"
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	for attempt := 0; ; attempt++ {
		if c.Limiter != nil {
			if err := c.Limiter.Wait(ctx); err != nil {
				return nil, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", c.UserAgent)
		req.Header.Set("Accept", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("MusicBrainz: %w", err)
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
		_ = res.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("MusicBrainz: %w", err)
		}
		switch {
		case res.StatusCode == http.StatusOK:
			return body, nil
		case res.StatusCode == http.StatusNotFound:
			return nil, ErrNotFound
		case res.StatusCode == http.StatusServiceUnavailable && attempt < retries:
			// Rate limited: back off before the next attempt.
			if c.Limiter != nil {
				if err := c.Limiter.sleep(ctx, time.Duration(attempt+1)*c.Limiter.Interval); err != nil {
					return nil, err
				}
			}
			continue
		default:
			return nil, fmt.Errorf("MusicBrainz: %s", res.Status)
		}
	}
}

// Limiter spaces requests at least Interval apart. Now and Sleep are
// replaceable so tests control time.
type Limiter struct {
	Interval time.Duration
	Now      func() time.Time
	Sleep    func(ctx context.Context, d time.Duration) error

	mu   sync.Mutex
	last time.Time
}

// NewLimiter returns a limiter on the real clock.
func NewLimiter(interval time.Duration) *Limiter {
	return &Limiter{Interval: interval}
}

// Wait blocks until the next request may be sent.
func (l *Limiter) Wait(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if !l.last.IsZero() {
		if d := l.last.Add(l.Interval).Sub(now); d > 0 {
			if err := l.sleep(ctx, d); err != nil {
				return err
			}
			now = l.now()
		}
	}
	l.last = now
	return nil
}

func (l *Limiter) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *Limiter) sleep(ctx context.Context, d time.Duration) error {
	if l.Sleep != nil {
		return l.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
