// Package art implements the cover art policy: choosing an album's cover
// image, the master cover.<ext> it becomes, and the embedded copy derived
// from it. Each transform returns its input unchanged when the input
// already satisfies the policy, so applying it again never re-encodes.
package art

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/image/draw"

	"github.com/belak/turnip/internal/config"
)

// Formats Turnip handles.
const (
	JPEG = "jpeg"
	PNG  = "png"
)

// CoverStem is the file name of the master cover, before its extension.
const CoverStem = "cover"

// Policy holds the configured limits.
type Policy struct {
	MasterMax int
	EmbedMax  int
	Quality   int
	Names     []string
}

// FromConfig builds a policy from the [art] config.
func FromConfig(c config.Art) Policy {
	return Policy{MasterMax: c.MasterMax, EmbedMax: c.EmbedMax, Quality: c.JPEGQuality, Names: c.CoverNames}
}

// Info describes an image.
type Info struct {
	Format      string
	Width       int
	Height      int
	Progressive bool
}

// Inspect reads an image's format, size, and, for JPEG, whether it is
// progressive.
func Inspect(data []byte) (Info, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Info{}, fmt.Errorf("decode image: %w", err)
	}
	if format != JPEG && format != PNG {
		return Info{}, fmt.Errorf("unsupported image format %s", format)
	}
	info := Info{Format: format, Width: cfg.Width, Height: cfg.Height}
	if format == JPEG {
		info.Progressive = progressive(data)
	}
	return info, nil
}

// Ext returns the file extension for a format.
func Ext(format string) string {
	if format == PNG {
		return ".png"
	}
	return ".jpg"
}

// MIME returns the MIME type for a format.
func MIME(format string) string {
	if format == PNG {
		return "image/png"
	}
	return "image/jpeg"
}

// IsImageName reports whether a file name has an image extension the art
// policy considers.
func IsImageName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png":
		return true
	default:
		return false
	}
}

// Candidate is an image file that could become the cover.
type Candidate struct {
	// Name is the path relative to the album directory.
	Name   string
	Width  int
	Height int
}

// Choose picks the cover from candidates: images whose file stem equals a
// cover name, compared case-insensitively, in cover-name order, then the
// largest. It returns false when none qualifies.
func (p Policy) Choose(cands []Candidate) (Candidate, bool) {
	rank := func(c Candidate) int {
		base := filepath.Base(c.Name)
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		for i, n := range p.Names {
			if strings.EqualFold(stem, n) {
				return i
			}
		}
		return -1
	}
	var matched []Candidate
	for _, c := range cands {
		if IsImageName(c.Name) && rank(c) >= 0 {
			matched = append(matched, c)
		}
	}
	if len(matched) == 0 {
		return Candidate{}, false
	}
	slices.SortStableFunc(matched, func(a, b Candidate) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		if aa, ab := a.Width*a.Height, b.Width*b.Height; aa != ab {
			return ab - aa
		}
		return strings.Compare(a.Name, b.Name)
	})
	return matched[0], true
}

// Master returns the master cover content for a source image and its
// format. It is resized only if wider than MasterMax, keeping its format; a
// progressive JPEG becomes baseline even when not resized. Otherwise the
// input is returned as is.
func (p Policy) Master(data []byte) ([]byte, string, error) {
	info, err := Inspect(data)
	if err != nil {
		return nil, "", err
	}
	if info.Width <= p.MasterMax && !info.Progressive {
		return data, info.Format, nil
	}
	img, err := decode(data)
	if err != nil {
		return nil, "", err
	}
	img = fit(img, p.MasterMax)
	out, err := encode(img, info.Format, p.Quality)
	if err != nil {
		return nil, "", err
	}
	return out, info.Format, nil
}

// Embedded returns the embedded front cover for a master cover: a baseline
// JPEG no wider than EmbedMax. A cover that already is one is returned as
// is.
func (p Policy) Embedded(cover []byte) ([]byte, error) {
	info, err := Inspect(cover)
	if err != nil {
		return nil, err
	}
	if info.Format == JPEG && !info.Progressive && info.Width <= p.EmbedMax {
		return cover, nil
	}
	img, err := decode(cover)
	if err != nil {
		return nil, err
	}
	return encode(fit(img, p.EmbedMax), JPEG, p.Quality)
}

func decode(data []byte) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode image: %w", err)
	}
	return img, nil
}

// fit scales img down to maxWidth, keeping its aspect ratio. Narrower
// images are returned unchanged.
func fit(img image.Image, maxWidth int) image.Image {
	b := img.Bounds()
	if b.Dx() <= maxWidth {
		return img
	}
	height := max(1, (b.Dy()*maxWidth+b.Dx()/2)/b.Dx())
	dst := image.NewRGBA(image.Rect(0, 0, maxWidth, height))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	return dst
}

func encode(img image.Image, format string, quality int) ([]byte, error) {
	var buf bytes.Buffer
	var err error
	switch format {
	case JPEG:
		// image/jpeg always writes baseline.
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
	case PNG:
		err = png.Encode(&buf, img)
	default:
		err = errors.New("unsupported format " + format)
	}
	if err != nil {
		return nil, fmt.Errorf("encode image: %w", err)
	}
	return buf.Bytes(), nil
}

// progressive reports whether a JPEG's frame header is progressive
// (SOF2, SOF6, SOF10, or SOF14).
func progressive(data []byte) bool {
	i := 2
	for i+4 <= len(data) {
		if data[i] != 0xff {
			return false
		}
		marker := data[i+1]
		switch {
		case marker == 0xff:
			i++
			continue
		case marker == 0xd8 || (marker >= 0xd0 && marker <= 0xd7) || marker == 0x01:
			i += 2
			continue
		case marker == 0xc2 || marker == 0xc6 || marker == 0xca || marker == 0xce:
			return true
		case marker >= 0xc0 && marker <= 0xcf && marker != 0xc4 && marker != 0xc8 && marker != 0xcc:
			return false
		case marker == 0xda || marker == 0xd9:
			return false
		}
		length := int(data[i+2])<<8 | int(data[i+3])
		i += 2 + length
	}
	return false
}
