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

// FrontCover fetches a release's front cover from the Cover Art Archive,
// or nil when it has none.
func (c *Client) FrontCover(ctx context.Context, id string) ([]byte, error) {
	base := c.CoverArtURL
	if base == "" {
		base = DefaultCoverArtURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+"/release/"+id+"/front", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	res, err := c.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch front cover: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, nil
	default:
		return nil, fmt.Errorf("fetch front cover: %s", res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("fetch front cover: %w", err)
	}
	return body, nil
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
	q := url.Values{}
	q.Set("query", strings.Join(terms, " AND "))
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
