// Package tags reads audio file tags and properties through TagLib.
package tags

import (
	"bytes"
	"fmt"
	"image"
	_ "image/jpeg" // decode embedded JPEG dimensions
	_ "image/png"  // decode embedded PNG dimensions
	"maps"
	"slices"
	"time"

	"go.senan.xyz/taglib"

	"github.com/belak/turnip/internal/meta"
)

// File is one audio file as read.
type File struct {
	Path string
	// Tags holds every tag TagLib reports, keyed by its property name,
	// including tags outside the registry.
	Tags  map[string][]string
	Audio Audio
	// Images are the embedded pictures, in file order.
	Images []Image
}

// Audio is a file's stream format.
type Audio struct {
	Format     string
	Length     time.Duration
	SampleRate int
	BitDepth   int
	Channels   int
}

// Image is an embedded picture. Width and Height are zero when the data
// could not be decoded.
type Image struct {
	Type   string
	MIME   string
	Width  int
	Height int
}

// Read reads a file's tags, audio properties, and embedded pictures.
func Read(path string) (*File, error) {
	tags, err := taglib.ReadTags(path)
	if err != nil {
		return nil, fmt.Errorf("read tags from %s: %w", path, err)
	}
	props, err := taglib.ReadProperties(path)
	if err != nil {
		return nil, fmt.Errorf("read properties from %s: %w", path, err)
	}

	f := &File{
		Path: path,
		Tags: tags,
		Audio: Audio{
			Format:     props.Format,
			Length:     props.Length,
			SampleRate: int(props.SampleRate),
			BitDepth:   int(props.BitDepth),
			Channels:   int(props.Channels),
		},
	}
	if f.Tags == nil {
		f.Tags = map[string][]string{}
	}

	for i, desc := range props.Images {
		img := Image{Type: desc.Type, MIME: desc.MIMEType}
		data, err := taglib.ReadImageOptions(path, i)
		if err != nil {
			return nil, fmt.Errorf("read image %d from %s: %w", i, path, err)
		}
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
			img.Width, img.Height = cfg.Width, cfg.Height
		}
		f.Images = append(f.Images, img)
	}
	return f, nil
}

// Snapshot returns the file's tags as an import snapshot entry.
func (f *File) Snapshot() meta.TrackTags {
	return meta.TrackTags{Tags: f.Tags}
}

// Values returns the file's values for a registry field, from the first of
// its tags that is present.
func (f *File) Values(field meta.Field) []string {
	return meta.TagValues(f.Tags, field.Tags)
}

// Unmanaged returns the names of tags outside the registry, which a
// Turnip write strips.
func (f *File) Unmanaged() []string {
	var out []string
	for _, tag := range slices.Sorted(maps.Keys(f.Tags)) {
		if !meta.IsKeptTag(tag) {
			out = append(out, tag)
		}
	}
	return out
}
