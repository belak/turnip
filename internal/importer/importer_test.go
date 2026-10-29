package importer

import (
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
)

func TestParseReleaseID(t *testing.T) {
	const id = "7e2d1c3a-0000-4000-8000-000000000001"
	for _, in := range []string{
		id,
		" " + id + " ",
		"https://musicbrainz.org/release/" + id,
		"https://musicbrainz.org/release/" + id + "/discids",
	} {
		got, err := ParseReleaseID(in)
		assert.NoError(t, err, in)
		assert.Equal(t, id, got)
	}
	_, err := ParseReleaseID("https://musicbrainz.org/release-group/" + id)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "release-group URLs")
	_, err = ParseReleaseID("kind of blue")
	assert.Error(t, err)
}

func TestSidecar(t *testing.T) {
	s := config.Default().Sidecars
	assert.True(t, sidecar(s, "rip.log"))
	assert.True(t, sidecar(s, "Scans/back.jpg"))
	assert.False(t, sidecar(s, "list.m3u"))
	assert.False(t, sidecar(s, "sub/list.m3u8"))
	s.Include = []string{"*.log"}
	assert.False(t, sidecar(s, "cover.jpg"))
}
