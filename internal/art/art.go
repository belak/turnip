// Package art is the art stage: it chooses an album's cover file and
// embeds a copy of it in every file (stage.go), under the cover art
// policy here. The cover file keeps the chosen image as it is. Each
// transform returns its input unchanged when the input already satisfies
// the policy, so applying it again never re-encodes.
package art

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"strings"

	"golang.org/x/image/draw"

	"github.com/belak/turnip/internal/config"
)

// Format is an image format, as image.DecodeConfig names it.
type Format string

// Formats Turnip handles.
const (
	JPEG Format = "jpeg"
	PNG  Format = "png"
)

// CoverStem is the file name of the cover, before its extension.
const CoverStem = "cover"

// Policy holds the configured limits.
type Policy struct {
	EmbedMax int
	Quality  int
	Names    []string
}

// FromConfig builds a policy from the [art] config.
func FromConfig(c config.Art) Policy {
	return Policy{EmbedMax: c.EmbedMax, Quality: c.JPEGQuality, Names: c.CoverNames}
}

// Info describes an image.
type Info struct {
	Format      Format
	Width       int
	Height      int
	Progressive bool
}

// Inspect reads an image's format, size, and, for JPEG, whether it is
// progressive.
func Inspect(data []byte) (Info, error) {
	cfg, name, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Info{}, fmt.Errorf("decode image: %w", err)
	}
	format := Format(name)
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
func Ext(format Format) string {
	if format == PNG {
		return ".png"
	}
	return ".jpg"
}

// MIME returns the MIME type for a format.
func MIME(format Format) string {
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

// Embedded returns the embedded front cover for a cover image: a baseline
// JPEG with neither side over EmbedMax. A cover that already is one is
// returned as is.
func (p Policy) Embedded(cover []byte) ([]byte, error) {
	info, err := Inspect(cover)
	if err != nil {
		return nil, err
	}
	if info.Format == JPEG && !info.Progressive && info.Width <= p.EmbedMax && info.Height <= p.EmbedMax {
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

// fit scales img down so neither side exceeds maxSide, keeping its aspect
// ratio. Smaller images are returned unchanged.
func fit(img image.Image, maxSide int) image.Image {
	b := img.Bounds()
	if b.Dx() <= maxSide && b.Dy() <= maxSide {
		return img
	}
	w, h := maxSide, max(1, (b.Dy()*maxSide+b.Dx()/2)/b.Dx())
	if b.Dy() > b.Dx() {
		w, h = max(1, (b.Dx()*maxSide+b.Dy()/2)/b.Dy()), maxSide
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	return dst
}

func encode(img image.Image, format Format, quality int) ([]byte, error) {
	var buf bytes.Buffer
	var err error
	switch format {
	case JPEG:
		// image/jpeg always writes baseline.
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
	case PNG:
		err = png.Encode(&buf, img)
	default:
		err = fmt.Errorf("unsupported format %s", format)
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
