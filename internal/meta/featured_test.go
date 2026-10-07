package meta

import (
	"testing"

	"github.com/alecthomas/assert/v2"
)

func TestMoveFeatured(t *testing.T) {
	tests := []struct {
		artist, albumArtist, title string
		wantArtist, wantTitle      string
	}{
		{"A feat. B", "A", "Song", "A", "Song (feat. B)"},
		{"A ft. B & C", "A", "Song", "A", "Song (feat. B & C)"},
		{"A & B", "A", "Song", "A", "Song (feat. B)"},
		{"A with B", "A", "Song", "A", "Song (feat. B)"},
		{"A featuring B", "A", "Song (feat. B)", "A", "Song (feat. B)"},
		{"B feat. A", "A", "Song", "A", "Song (feat. B)"},
		{"Simon & Garfunkel", "Simon & Garfunkel", "Song", "Simon & Garfunkel", "Song"},
		{"C feat. D", "A", "Song", "C feat. D", "Song"},
		{"A", "A", "Song", "A", "Song"},
		{"A feat. B", "", "Song", "A feat. B", "Song"},
		{"A Feat. B", "A", "Song", "A", "Song (feat. B)"},
	}
	for _, tt := range tests {
		artist, title := MoveFeatured(tt.artist, tt.albumArtist, tt.title, "(feat. {})")
		assert.Equal(t, tt.wantArtist, artist, tt.artist)
		assert.Equal(t, tt.wantTitle, title, tt.artist)
	}
}
