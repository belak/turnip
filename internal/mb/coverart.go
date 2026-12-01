package mb

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
)

// CoverImage is one image in a release's Cover Art Archive listing.
type CoverImage struct {
	ID       ImageID  `json:"id"`
	Types    []string `json:"types"`
	Front    bool     `json:"front"`
	Approved bool     `json:"approved"`
	Image    string   `json:"image"`
}

// ImageID is a Cover Art Archive image ID, which the archive sends as a
// number or a string.
type ImageID string

// UnmarshalJSON reads either form.
func (id *ImageID) UnmarshalJSON(b []byte) error {
	*id = ImageID(strings.Trim(string(b), `"`))
	return nil
}

// Ext is the image's file extension, from its URL.
func (c CoverImage) Ext() string {
	ext := strings.ToLower(path.Ext(c.Image))
	if ext == ".jpeg" {
		return ".jpg"
	}
	return ext
}

// Front returns the listing's front cover, preferring an approved one.
func Front(images []CoverImage) (CoverImage, bool) {
	var found *CoverImage
	for i := range images {
		img := &images[i]
		if img.Front && (found == nil || (img.Approved && !found.Approved)) {
			found = img
		}
	}
	if found == nil {
		return CoverImage{}, false
	}
	return *found, true
}

// DecodeCoverArt reads a Cover Art Archive listing.
func DecodeCoverArt(data []byte) ([]CoverImage, error) {
	var out struct {
		Images []CoverImage `json:"images"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode Cover Art Archive listing: %w", err)
	}
	return out.Images, nil
}

// CoverArtIndex lists a release's images in the Cover Art Archive, with
// the raw JSON. A release with no images has an empty listing.
func (c *Client) CoverArtIndex(ctx context.Context, id string) ([]CoverImage, []byte, error) {
	base := c.CoverArtURL
	if base == "" {
		base = DefaultCoverArtURL
	}
	body, found, err := c.get(ctx, strings.TrimSuffix(base, "/")+"/release/"+id)
	if err != nil || !found {
		return nil, []byte(`{"images":[]}`), err
	}
	images, err := DecodeCoverArt(body)
	return images, body, err
}

// CoverArtImage fetches an image the listing names.
func (c *Client) CoverArtImage(ctx context.Context, url string) ([]byte, error) {
	body, found, err := c.get(ctx, url)
	if err == nil && !found {
		err = fmt.Errorf("%s: not found", url)
	}
	return body, err
}

func (c *Client) get(ctx context.Context, url string) ([]byte, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", c.UserAgent)
	res, err := c.client().Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("cover art archive: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, false, nil
	default:
		return nil, false, fmt.Errorf("cover art archive: %s", res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return nil, false, fmt.Errorf("cover art archive: %w", err)
	}
	return body, true, nil
}
