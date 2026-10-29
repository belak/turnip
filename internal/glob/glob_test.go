package glob

import (
	"testing"

	"github.com/alecthomas/assert/v2"
)

func TestMatch(t *testing.T) {
	tests := []struct {
		pattern, rel string
		want         bool
	}{
		{"**", "a/b/c.flac", true},
		{"**", "c.flac", true},
		{"*.m3u", "list.m3u", true},
		{"*.m3u", "sub/list.m3u", true},
		{"*.m3u", "list.m3u8", false},
		{"Miles Davis/**", "Miles Davis/Kind of Blue (1959)/01. So What.mp3", true},
		{"Miles Davis/**", "Bill Evans/x.mp3", false},
		{"**/scans/*", "scans/back.jpg", true},
		{"**/scans/*", "a/scans/back.jpg", true},
		{"**/scans/*", "a/scans/deep/back.jpg", false},
		{"a/*/c", "a/b/c", true},
		{"a/*/c", "a/b/x/c", false},
		{"a/**/c", "a/c", true},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, Match(tt.pattern, tt.rel), "%s ~ %s", tt.pattern, tt.rel)
	}
}

func TestValidate(t *testing.T) {
	assert.NoError(t, Validate("**/*.jpg"))
	assert.Error(t, Validate("["))
	assert.Error(t, Validate(""))
}
