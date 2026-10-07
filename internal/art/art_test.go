package art

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/fixture"
)

func policy() Policy {
	return FromConfig(config.Default().Art)
}

func TestChoose(t *testing.T) {
	p := policy()
	tests := []struct {
		name  string
		cands []Candidate
		want  string
	}{
		{name: "exact stem", cands: []Candidate{{Name: "cover.jpg"}}, want: "cover.jpg"},
		{name: "case-insensitive", cands: []Candidate{{Name: "Folder.PNG"}}, want: "Folder.PNG"},
		{name: "descriptive name gets nothing", cands: []Candidate{{Name: "Kind of Blue - Front.jpg"}, {Name: "back.jpg"}}},
		{name: "cover-name order", cands: []Candidate{{Name: "folder.jpg", Width: 2000, Height: 2000}, {Name: "front.jpg", Width: 10, Height: 10}}, want: "front.jpg"},
		{name: "largest wins a tie", cands: []Candidate{{Name: "cover.png", Width: 500, Height: 500}, {Name: "Cover.jpg", Width: 1200, Height: 1200}}, want: "Cover.jpg"},
		{name: "not an image", cands: []Candidate{{Name: "cover.pdf"}}},
		{name: "in a disc directory", cands: []Candidate{{Name: "CD1/cover.jpg"}}, want: "CD1/cover.jpg"},
		{name: "none", cands: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := p.Choose(tt.cands)
			assert.Equal(t, tt.want != "", ok)
			assert.Equal(t, tt.want, got.Name)
		})
	}
}

func TestMaster(t *testing.T) {
	p := policy()
	progressiveJPEG, err := os.ReadFile(filepath.Join("testdata", "progressive.jpg"))
	assert.NoError(t, err)

	tests := []struct {
		name      string
		in        []byte
		format    string
		width     int
		unchanged bool
	}{
		{name: "small baseline jpeg kept", in: fixture.JPEG(t, 800, 800), format: JPEG, width: 800, unchanged: true},
		{name: "small png kept", in: fixture.PNG(t, 600, 600), format: PNG, width: 600, unchanged: true},
		{name: "large jpeg resized", in: fixture.JPEG(t, 1600, 1000), format: JPEG, width: 1200},
		{name: "large png stays png", in: fixture.PNG(t, 1500, 1500), format: PNG, width: 1200},
		{name: "progressive becomes baseline", in: progressiveJPEG, format: JPEG, width: 300},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, format, err := p.Master(tt.in)
			assert.NoError(t, err)
			assert.Equal(t, tt.format, format)
			info, err := Inspect(out)
			assert.NoError(t, err)
			assert.Equal(t, tt.width, info.Width)
			assert.False(t, info.Progressive)
			assert.Equal(t, tt.unchanged, string(out) == string(tt.in))

			// Applying the policy again changes nothing.
			again, _, err := p.Master(out)
			assert.NoError(t, err)
			assert.Equal(t, out, again)
		})
	}

	info, err := Inspect(progressiveJPEG)
	assert.NoError(t, err)
	assert.True(t, info.Progressive)

	_, _, err = p.Master([]byte("not an image"))
	assert.Error(t, err)
}

func TestEmbedded(t *testing.T) {
	p := policy()
	small := fixture.JPEG(t, 400, 400)
	out, err := p.Embedded(small)
	assert.NoError(t, err)
	assert.Equal(t, small, out)

	for _, in := range [][]byte{fixture.JPEG(t, 1200, 900), fixture.PNG(t, 300, 300)} {
		out, err := p.Embedded(in)
		assert.NoError(t, err)
		info, err := Inspect(out)
		assert.NoError(t, err)
		assert.Equal(t, JPEG, info.Format)
		assert.False(t, info.Progressive)
		assert.True(t, info.Width <= 500)
		again, err := p.Embedded(out)
		assert.NoError(t, err)
		assert.Equal(t, out, again)
	}

	out, err = p.Embedded(fixture.JPEG(t, 1200, 900))
	assert.NoError(t, err)
	info, err := Inspect(out)
	assert.NoError(t, err)
	assert.Equal(t, 500, info.Width)
	assert.Equal(t, 375, info.Height)
}
