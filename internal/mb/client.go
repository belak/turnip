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

// DefaultCoverArtURL is the Cover Art Archive root.
const DefaultCoverArtURL = "https://coverartarchive.org"

// ErrNotFound is returned for a release MusicBrainz does not have.
var ErrNotFound = errors.New("not found on MusicBrainz")

// Client talks to the MusicBrainz web service and the Cover Art Archive.
// MusicBrainz requests are serialized by the limiter.
type Client struct {
	BaseURL     string
	CoverArtURL string
	HTTP        *http.Client
	UserAgent   string
	Limiter     *Limiter
}

// Release looks up a release by ID, with its tracks, and returns it with
// the raw JSON it was decoded from.
func (c *Client) Release(ctx context.Context, id string) (*Release, []byte, error) {
	if !IsMBID(id) {
		return nil, nil, fmt.Errorf("%q is not a MusicBrainz release ID", id)
	}
	body, err := c.fetch(ctx, "release/"+id+"?inc="+releaseInc)
	if err != nil {
		return nil, nil, err
	}
	r, err := Decode(body)
	return r, body, err
}

func (c *Client) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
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
	return c.search(ctx, strings.Join(terms, " AND "))
}

// GroupReleases searches the releases in a release group.
func (c *Client) GroupReleases(ctx context.Context, id string) ([]Release, error) {
	if !IsMBID(id) {
		return nil, fmt.Errorf("%q is not a MusicBrainz release group ID", id)
	}
	return c.search(ctx, "rgid:"+id)
}

func (c *Client) search(ctx context.Context, query string) ([]Release, error) {
	q := url.Values{}
	q.Set("query", query)
	q.Set("limit", strconv.Itoa(SearchLimit))
	body, err := c.fetch(ctx, "release?"+q.Encode())
	if err != nil {
		return nil, err
	}
	return DecodeSearch(body)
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
	client := c.client()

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
