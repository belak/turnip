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

func TestProgressive(t *testing.T) {
	progressiveJPEG, err := os.ReadFile(filepath.Join("testdata", "progressive.jpg"))
	assert.NoError(t, err)
	info, err := Inspect(progressiveJPEG)
	assert.NoError(t, err)
	assert.True(t, info.Progressive)

	out, err := policy().Embedded(progressiveJPEG)
	assert.NoError(t, err)
	info, err = Inspect(out)
	assert.NoError(t, err)
	assert.False(t, info.Progressive)
}

func TestEmbedded(t *testing.T) {
	p := policy()
	small := fixture.JPEG(t, 400, 400)
	out, err := p.Embedded(small)
	assert.NoError(t, err)
	assert.Equal(t, small, out)

	for _, in := range [][]byte{fixture.JPEG(t, 1200, 900), fixture.JPEG(t, 900, 1200), fixture.PNG(t, 300, 300)} {
		out, err := p.Embedded(in)
		assert.NoError(t, err)
		info, err := Inspect(out)
		assert.NoError(t, err)
		assert.Equal(t, JPEG, info.Format)
		assert.False(t, info.Progressive)
		assert.True(t, info.Width <= 1024 && info.Height <= 1024)
		again, err := p.Embedded(out)
		assert.NoError(t, err)
		assert.Equal(t, out, again)
	}

	for _, tt := range []struct{ w, h, wantW, wantH int }{
		{1200, 900, 1024, 768},
		{900, 1200, 768, 1024},
	} {
		out, err = p.Embedded(fixture.JPEG(t, tt.w, tt.h))
		assert.NoError(t, err)
		info, err := Inspect(out)
		assert.NoError(t, err)
		assert.Equal(t, [2]int{tt.wantW, tt.wantH}, [2]int{info.Width, info.Height})
	}
}
