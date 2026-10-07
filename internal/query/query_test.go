package query

import (
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/meta"
)

func TestQuery(t *testing.T) {
	m := &meta.Album{Album: "Crazy Rhythm", AlbumArtist: "Jonathan Doyle Sextet", Date: "2015-03-01",
		Tracks: []*meta.Track{{Title: "Allegro con brio", Number: 1}, {Title: "Blues", Number: 2}}}
	m.Derive()
	env := Env(m, Facts{Path: "Jonathan Doyle Sextet/Crazy Rhythm (2015)", TrackPaths: []string{"a/01.flac", "a/02.flac"}})

	tests := []struct {
		src  string
		want bool
	}{
		{`albumartist contains "Doyle" && year >= 2015`, true},
		{`year < 2015`, false},
		{`any(tracks, .title matches "(?i)allegro")`, true},
		{`all(tracks, .number > 1)`, false},
		{`path startsWith "Jonathan Doyle Sextet/"`, true},
		{`!matched && !has_art`, true},
		{`any(tracks, .path endsWith "02.flac")`, true},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			q, err := Compile(tt.src)
			assert.NoError(t, err)
			got, err := q.Match(env)
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCompileErrors(t *testing.T) {
	for _, src := range []string{`albumartits == "x"`, `album`, `any(tracks, .titel == "x")`, `album ==`} {
		t.Run(src, func(t *testing.T) {
			_, err := Compile(src)
			assert.Error(t, err)
		})
	}
}
