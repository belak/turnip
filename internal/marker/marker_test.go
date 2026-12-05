package marker_test

import (
	"errors"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/marker"
)

func TestMarker(t *testing.T) {
	dir := t.TempDir()
	err := marker.Check(dir, marker.Mirror, "default")
	assert.True(t, errors.Is(err, marker.ErrMissing), "%v", err)
	assert.EqualError(t, err, "no .turnip-mirror in "+dir+": marker missing")

	wrote, err := marker.Write(dir, marker.Mirror, "default")
	assert.NoError(t, err)
	assert.True(t, wrote)
	assert.NoError(t, marker.Check(dir, marker.Mirror, "default"))

	wrote, err = marker.Write(dir, marker.Mirror, "default")
	assert.NoError(t, err)
	assert.False(t, wrote, "already marked")

	_, err = marker.Write(dir, marker.Mirror, "car")
	assert.EqualError(t, err, dir+` is marked "default", not "car" (see .turnip-mirror)`)
	assert.EqualError(t, marker.Check(dir, marker.Mirror, "car"), dir+` is marked "default", not "car" (see .turnip-mirror)`)
}
