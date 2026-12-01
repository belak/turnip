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
