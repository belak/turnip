package intent_test

import (
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/meta"
)

const hand = `# my notes on this album
mb_release = "` + release + `"   # the 1997 remaster

[album]
genre = "Jazz"   # mine

[track."` + idA + `"]   # 01. So What.flac
lyrics = """
[not a table]
"""

[track."` + idB + `:a.flac"]   # a.flac
`

func TestEdit(t *testing.T) {
	other := "00000000-0000-4000-8000-000000000009"
	got := intent.Edit([]byte(hand), intent.Edits{
		Release: &other,
		Fields:  meta.TagFields(),
		Album:   meta.Layer{"date": {"1959"}},
		Tables: []intent.Table{
			{Key: idA, Set: meta.Layer{"composer": {"Miles Davis"}, "title": {"So What"}}},
			{Key: idC, Comment: "05. Gone.flac", Set: meta.Layer{"title": {"Gone"}}},
		},
		Rekey: []intent.Rekey{{Old: idB + ":a.flac", New: idB + ":02. A.flac", OldName: "a.flac", NewName: "02. A.flac"}},
	})
	assert.Equal(t, `# my notes on this album
mb_release = "`+other+`"

[album]
genre = "Jazz"   # mine
date = "1959"

[track."`+idA+`"]   # 01. So What.flac
lyrics = """
[not a table]
"""
title    = "So What"
composer = "Miles Davis"

[track."`+idB+`:02. A.flac"]   # 02. A.flac

[track."`+idC+`"]   # 05. Gone.flac
title = "Gone"
`, string(got))

	in, err := intent.Parse(got, []intent.File{{Name: "01. So What.flac", AudioID: idA}, {Name: "02. A.flac", AudioID: idB}, {Name: "05. Gone.flac", AudioID: idC}}, meta.TagFields())
	assert.NoError(t, err)
	assert.Equal(t, other, in.Release)
}

func TestEditAddsAlbum(t *testing.T) {
	got := intent.Edit([]byte("mb_release = \"\"\n\n[track.\""+idA+"\"]\ntitle = \"x\"\n"), intent.Edits{
		Fields: meta.TagFields(), Album: meta.Layer{"album": {"A"}},
	})
	assert.Equal(t, "mb_release = \"\"\n\n[album]\nalbum = \"A\"\n\n[track.\""+idA+"\"]\ntitle = \"x\"\n", string(got))
	assert.Equal(t, "mb_release = \"\"\n", string(intent.Edit([]byte("mb_release = \"\"\n"), intent.Edits{})))
}
