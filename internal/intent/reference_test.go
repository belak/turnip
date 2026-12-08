package intent_test

import (
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/intent"
)

func TestReference(t *testing.T) {
	ref := intent.Reference([]intent.RefTable{
		{
			Label: "Justice/Cross (2017)/",
			Fields: []intent.RefField{
				{Name: "album", Value: []string{"✝"}},
				{Name: "date", Value: []string{"2017"}, Set: true, Base: []string{"2007-06-11"}, HasBase: true},
				{Name: "path.album", Value: []string{"Cross"}, Set: true},
			},
			Also: []string{"genre", "comment"},
		},
		{
			Key:   idB,
			Label: "03. D.A.N.C.E.flac",
			Fields: []intent.RefField{
				{Name: "title", Value: []string{"D.A.N.C.E"}, Set: true, Base: []string{"D.A.N.C.E."}, HasBase: true},
				{Name: "composer", Value: []string{"Gaspard Augé"}, Set: true, HasBase: true},
				{Name: "lyrics", Value: []string{"one\ntwo\n"}, Set: true},
			},
		},
	})
	assert.Equal(t, `#= [turnip: removed on save]
#=
#= Copy a line into the matching table above to override it. path.FIELD
#= (such as path.title) changes only what the field gives the path.
#=
#= [album]   # Justice/Cross (2017)/
#= album      = "✝"
#= date       = "2017"    # set above; MusicBrainz "2007-06-11"
#= path.album = "Cross"   # set above
#= also: genre, comment
#=
#= [track."`+idB+`"]   # 03. D.A.N.C.E.flac
#= title    = "D.A.N.C.E"      # set above; MusicBrainz "D.A.N.C.E."
#= composer = "Gaspard Augé"   # set above; MusicBrainz has none
#= lyrics   (2 lines)          # set above
`, string(ref))

	text := []byte("mb_release = \"\"\n\n[album]\ngenre = \"Jazz\"\n")
	buf := intent.WithReference(text, ref)
	assert.Equal(t, string(text), string(intent.StripReference(buf)), "opened and saved as is")

	// A line typed into the block without #= is kept; the rest goes.
	typed := append(buf, []byte("genre = \"Bop\"\n#= more\n")...)
	assert.Equal(t, string(text)+"genre = \"Bop\"\n", string(intent.StripReference(typed)))

	// #= lines above the marker, such as inside lyrics, stay.
	lyrics := []byte("lyrics = \"\"\"\n#= not ours\n\"\"\"\n")
	assert.Equal(t, string(lyrics), string(intent.StripReference(intent.WithReference(lyrics, ref))))
}

func TestRelabel(t *testing.T) {
	text := `mb_release = ""

[album]
genre = "Jazz"

[track."` + idA + `"]   # 1. So What
title = "So What"

[track."` + idB + `"]
lyrics = """
[track."` + idA + `"]   # not a heading
"""

[track.` + idC + `]   # left alone
`
	got := intent.Relabel([]byte(text), map[string]string{
		idA: "01. So What.flac",
		idB: "03. Blue in Green.flac",
	})
	assert.Equal(t, `mb_release = ""

[album]
genre = "Jazz"

[track."`+idA+`"]   # 01. So What.flac
title = "So What"

[track."`+idB+`"]   # 03. Blue in Green.flac
lyrics = """
[track."`+idA+`"]   # not a heading
"""

[track.`+idC+`]   # left alone
`, string(got))

	bad := []byte("[track.\"" + idA + "\"\n")
	assert.Equal(t, string(bad), string(intent.Relabel(bad, map[string]string{idA: "x"})), "text that does not parse is left as it is")
}
