package tags

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"go.senan.xyz/taglib"
)

// GainPrefix starts the ReplayGain tags, which gain owns.
const GainPrefix = "REPLAYGAIN_"

// IsGain reports whether a tag is a ReplayGain tag.
func IsGain(tag string) bool { return strings.HasPrefix(tag, GainPrefix) }

// Change is a selective write. Each family it sets replaces that family
// in the file and leaves the others alone: the text tags (every tag but
// REPLAYGAIN_*), the ReplayGain tags, and the pictures.
type Change struct {
	// Text, when non-nil, becomes every tag but the ReplayGain ones.
	Text map[string][]string
	// Gain, when non-nil, becomes the ReplayGain tags.
	Gain map[string][]string
	// Pictures replaces every picture with Front, or with none when Front
	// is nil.
	Pictures bool
	Front    *Picture
}

// Picture is an embedded front cover to write.
type Picture struct {
	MIME string
	Data []byte
}

// Empty reports whether the change writes nothing.
func (c Change) Empty() bool { return c.Text == nil && c.Gain == nil && !c.Pictures }

// Merge combines two changes to one file. It fails when both set the same
// family.
func Merge(a, b Change) (Change, error) {
	out := a
	if b.Text != nil {
		if a.Text != nil {
			return Change{}, fmt.Errorf("two writes of the text tags")
		}
		out.Text = b.Text
	}
	if b.Gain != nil {
		if a.Gain != nil {
			return Change{}, fmt.Errorf("two writes of the ReplayGain tags")
		}
		out.Gain = b.Gain
	}
	if b.Pictures {
		if a.Pictures {
			return Change{}, fmt.Errorf("two writes of the pictures")
		}
		out.Pictures, out.Front = true, b.Front
	}
	return out, nil
}

// Apply returns the tags a file holds after c, from the tags it holds now.
func (c Change) Apply(current map[string][]string) map[string][]string {
	out := map[string][]string{}
	for k, v := range current {
		if (IsGain(k) && c.Gain == nil) || (!IsGain(k) && c.Text == nil) {
			out[k] = slices.Clone(v)
		}
	}
	for k, v := range c.Text {
		if !IsGain(k) && len(v) > 0 {
			out[k] = slices.Clone(v)
		}
	}
	for k, v := range c.Gain {
		if IsGain(k) && len(v) > 0 {
			out[k] = slices.Clone(v)
		}
	}
	return out
}

// Update applies a selective write to a file in place. Callers write a
// staged copy and verify it before publishing.
func Update(path string, c Change) error {
	if c.Text != nil || c.Gain != nil {
		current, err := taglib.ReadTags(path)
		if err != nil {
			return fmt.Errorf("read tags from %s: %w", path, err)
		}
		want := c.Apply(current)
		if err := taglib.WriteTags(path, want, taglib.Clear); err != nil {
			return fmt.Errorf("write tags to %s: %w", path, err)
		}
	}
	if !c.Pictures {
		return nil
	}
	props, err := taglib.ReadProperties(path)
	if err != nil {
		return fmt.Errorf("read properties from %s: %w", path, err)
	}
	for i := len(props.Images) - 1; i >= 0; i-- {
		if err := taglib.WriteImageOptions(path, nil, i, "", "", ""); err != nil {
			return fmt.Errorf("remove picture from %s: %w", path, err)
		}
	}
	if c.Front != nil {
		if err := taglib.WriteImageOptions(path, c.Front.Data, 0, FrontCoverType, "", c.Front.MIME); err != nil {
			return fmt.Errorf("write cover to %s: %w", path, err)
		}
	}
	return nil
}

// Storable returns the text tags as a file of this name holds them once
// written. TagLib writes no ID3v2 track number of 0, so an MP3's pregap
// track has none; a FLAC holds every tag.
func Storable(name string, t map[string][]string) map[string][]string {
	v := t["TRACKNUMBER"]
	if !strings.EqualFold(filepath.Ext(name), ".mp3") || len(v) == 0 {
		return t
	}
	// "0", "00", or "0/12".
	if n, _, _ := strings.Cut(v[0], "/"); strings.Trim(n, "0") != "" {
		return t
	}
	out := maps.Clone(t)
	delete(out, "TRACKNUMBER")
	return out
}

// SameTags reports whether two tag maps hold the same tags and values.
func SameTags(a, b map[string][]string) bool {
	return maps.EqualFunc(a, b, slices.Equal)
}
