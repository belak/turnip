package intent_test

import (
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/intent"
)

var hintTables = []intent.RefTable{
	{
		Label: "Justice/Cross (2017)/",
		Fields: []intent.RefField{
			{Name: "album", Value: []string{"✝"}},
			{Name: "date", Value: []string{"2017"}, Set: true, Base: []string{"2007-06-11"}, HasBase: true},
			{Name: "genre", Value: []string{"Electronic"}, Set: true, HasBase: true},
			{Name: "path.album", Value: []string{"Cross"}, Set: true},
		},
		Also: []string{"comment"},
	},
	{
		Key:   idB,
		Label: "03. D.A.N.C.E.flac",
		Fields: []intent.RefField{
			{Name: "title", Value: []string{"D.A.N.C.E"}, Set: true, Base: []string{"D.A.N.C.E."}, HasBase: true},
			{Name: "artist", Value: []string{"Justice"}},
			{Name: "lyrics", Value: []string{"one\ntwo\n"}, Set: true},
		},
	},
	{
		Key:    idC,
		Label:  "04. Phantom.flac",
		Fields: []intent.RefField{{Name: "title", Value: []string{"Phantom"}}},
	},
}

const intro = `#= turnip: #= lines show what each field resolves to now. Uncomment one
#= (delete the "#= ") to override it; path.FIELD, such as path.title,
#= changes only what the field gives the path. Every #= line is removed
#= when you save.
#=
`

func TestWithHints(t *testing.T) {
	text := `mb_release = ""

[album]
date = "2017"
genre = "Electronic"
path.album = "Cross"

[track."` + idB + `"]   # 03. D.A.N.C.E.flac
title = "D.A.N.C.E"
lyrics = """
#= not a hint
"""
`
	got := intent.WithHints([]byte(text), hintTables)
	assert.Equal(t, intro+`mb_release = ""

[album]
#= -> Justice/Cross (2017)/
#= album = "✝"
#= date  = "2007-06-11"   # MusicBrainz
#= also: comment
date = "2017"
genre = "Electronic"
path.album = "Cross"

[track."`+idB+`"]   # 03. D.A.N.C.E.flac
#= title  = "D.A.N.C.E."   # MusicBrainz
#= artist = "Justice"
title = "D.A.N.C.E"
lyrics = """
#= not a hint
"""
#=
#= [track."`+idC+`"]   # 04. Phantom.flac
#= title = "Phantom"
`, string(got))

	assert.Equal(t, text, string(intent.StripHints(got)), "opened and saved as is")

	// A hint uncommented in place stays; the hints around it go.
	edited := []byte(strings.Replace(string(got), `#= artist = "Justice"`, `artist = "Justice & Friends"`, 1))
	want := strings.Replace(text, "title = \"D.A.N.C.E\"\n", "artist = \"Justice & Friends\"\ntitle = \"D.A.N.C.E\"\n", 1)
	assert.Equal(t, want, string(intent.StripHints(edited)))

	// Text that does not parse loses every #= line, and keeps the rest.
	assert.Equal(t, "x = \nkept\n", string(intent.StripHints([]byte("#= a\nx = \n#= b\nkept\n"))))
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
