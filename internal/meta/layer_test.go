package meta_test

import (
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/meta"
)

func TestResolve(t *testing.T) {
	base := meta.Values{"title": {"So What"}, "artist": {"Miles Davis"}, "composer": {"Miles Davis"}}
	cases := []struct {
		name  string
		track meta.Layer
		album meta.Layer
		want  meta.Values
	}{
		{
			name: "no layers is the base",
			want: base,
		},
		{
			name:  "album applies to every track",
			album: meta.Layer{"genre": {"Jazz"}},
			want:  meta.Values{"title": {"So What"}, "artist": {"Miles Davis"}, "composer": {"Miles Davis"}, "genre": {"Jazz"}},
		},
		{
			name:  "track wins over album",
			track: meta.Layer{"composer": {"Bill Evans"}},
			album: meta.Layer{"composer": {"Someone"}},
			want:  meta.Values{"title": {"So What"}, "artist": {"Miles Davis"}, "composer": {"Bill Evans"}},
		},
		{
			name:  "a cleared field removes the base value",
			album: meta.Layer{"artist": {}},
			want:  meta.Values{"title": {"So What"}, "composer": {"Miles Davis"}},
		},
		{
			name:  "a track clear wins over an album value",
			track: meta.Layer{"genre": nil},
			album: meta.Layer{"genre": {"Jazz"}},
			want:  base,
		},
		{
			name:  "a track value wins over an album clear",
			track: meta.Layer{"artist": {"Cannonball Adderley"}},
			album: meta.Layer{"artist": {}},
			want:  meta.Values{"title": {"So What"}, "artist": {"Cannonball Adderley"}, "composer": {"Miles Davis"}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := meta.Resolve(base, c.track, c.album)
			assert.Equal(t, c.want, got)
		})
	}
}

func TestResolveLocalHasNoBase(t *testing.T) {
	got := meta.Resolve(nil, meta.Layer{"title": {"Into the AM"}}, meta.Layer{"album": {"Into the AM"}, "date": {}})
	assert.Equal(t, meta.Values{"title": {"Into the AM"}, "album": {"Into the AM"}}, got)
}

func TestLayerLookup(t *testing.T) {
	l := meta.Layer{"genre": {"Jazz"}}
	l.Clear("date")

	v, ok := l.Lookup("genre")
	assert.True(t, ok)
	assert.Equal(t, []string{"Jazz"}, v)

	v, ok = l.Lookup("date")
	assert.True(t, ok)
	assert.Equal(t, 0, len(v))

	_, ok = l.Lookup("title")
	assert.False(t, ok)
	assert.Equal(t, []string{"genre", "date"}, l.Names())
}
