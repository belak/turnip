package tag_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/tag"
)

func kindOfBlue() *mb.Release {
	return release(1, "Kind of Blue", "Miles Davis", "So What", "Freddie Freeloader", "Blue in Green")
}

// rip is the album as Picard left it: the release ID in the tags, a title
// in the wrong case, and tags MusicBrainz does not supply.
func rip() *inspect.Album {
	common := []string{"ALBUM", "Kind Of Blue", "ALBUMARTIST", "Miles Davis", "MUSICBRAINZ_ALBUMID", mbid(1),
		"GENRE", "Jazz", "COMMENT", "EAC rip", "REPLAYGAIN_TRACK_GAIN", "-6.00 dB"}
	f := func(name, n, title string) inspect.File {
		return file(name, append([]string{"TITLE", title, "TRACKNUMBER", n, "MUSICBRAINZ_RELEASETRACKID", "rt-1-" + n}, common...)...)
	}
	return album(
		f("01 so what.flac", "1", "So What"),
		f("02 freddie.flac", "2", "Freddie Freeloader"),
		f("03 blue.flac", "3", "Blue In Green"),
	)
}

func input(a *inspect.Album, disk []byte, target tag.Target, r *mb.Release) tag.Input {
	return tag.Input{Album: a, Disk: disk, Text: disk, Fields: meta.TagFields(), Target: target, Release: r}
}

func make_(t *testing.T, in tag.Input) *tag.Plan {
	t.Helper()
	p, err := tag.Make(in)
	assert.NoError(t, err)
	return p
}

// tagged is the rip after its first tag.
func tagged(t *testing.T) (*inspect.Album, []byte) {
	t.Helper()
	in := input(rip(), nil, tag.Target{Release: mbid(1), Source: tag.FromTags}, kindOfBlue())
	return applied(in.Album, nil, make_(t, in))
}

func setTitle(r *mb.Release, pos int, title string) *mb.Release {
	r.Media[0].Tracks[pos-1].Title = title
	return r
}

func TestChoose(t *testing.T) {
	a := rip()
	local := &intent.Intent{}
	released := &intent.Intent{Release: mbid(2)}
	cases := []struct {
		name string
		req  tag.Request
		cur  *intent.Intent
		a    *inspect.Album
		want tag.Target
		ok   bool
	}{
		{"--local", tag.Request{Local: true}, released, a, tag.Target{Local: true, Source: tag.FromLocal}, true},
		{"--release beats turnip.toml", tag.Request{Release: mbid(3)}, released, a, tag.Target{Release: mbid(3), Source: tag.FromFlag}, true},
		{"turnip.toml beats tags", tag.Request{}, released, a, tag.Target{Release: mbid(2), Source: tag.FromIntent}, true},
		{"local turnip.toml", tag.Request{}, local, a, tag.Target{Local: true, Source: tag.FromIntent}, true},
		{"tags", tag.Request{}, nil, a, tag.Target{Release: mbid(1), Source: tag.FromTags}, true},
		{"tags disagree", tag.Request{}, nil, album(a.Files[0], file("x.flac", "MUSICBRAINZ_ALBUMID", mbid(9))), tag.Target{}, false},
		{"no tags", tag.Request{}, nil, album(file("x.flac")), tag.Target{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := tag.Choose(c.req, c.cur, c.a)
			assert.Equal(t, c.ok, ok)
			assert.Equal(t, c.want, got)
		})
	}
}

// TestScreens plans each case, checks it, checks that applying it and
// planning again changes nothing, and records the screen and turnip.toml
// in testdata/plans.golden.
func TestScreens(t *testing.T) {
	var out strings.Builder
	record := func(name string, p *tag.Plan) {
		out.WriteString("=== " + name + "\n" + screen(p))
		if p.Intent != nil {
			out.WriteString("--- " + intent.FileName + "\n" + string(p.Intent))
		}
		out.WriteString("\n")
	}

	t.Run("first tag from the tags' release ID", func(t *testing.T) {
		in := input(rip(), nil, tag.Target{Release: mbid(1), Source: tag.FromTags}, kindOfBlue())
		in.Raw, in.Refresh = []byte(`{}`), true
		p := make_(t, in)
		record(t.Name(), p)
		assert.Equal(t, 0, len(p.Errors))
		assert.Equal(t, 3, len(p.Edits))
		assert.Equal(t, mbid(1), p.CacheID)
		for _, e := range p.Edits {
			assert.Zero(t, e.Change.Gain, "tag leaves ReplayGain alone")
			assert.False(t, e.Change.Pictures)
			assert.Equal(t, []string{"Miles Davis"}, e.Change.Text["ALBUMARTIST"])
			assert.Zero(t, e.Change.Text["GENRE"])
		}
		assertIdempotent(t, in, p)
	})

	t.Run("--keep seeds genre", func(t *testing.T) {
		in := input(rip(), nil, tag.Target{Release: mbid(1), Source: tag.FromTags}, kindOfBlue())
		in.Keep = []string{"genre"}
		p := make_(t, in)
		record(t.Name(), p)
		assert.Contains(t, string(p.Intent), "[album]\ngenre = \"Jazz\"\n")
		assert.Equal(t, []string{"Jazz"}, p.Edits[0].Change.Text["GENRE"])
		assertIdempotent(t, in, p)
	})

	t.Run("a sparse hand-written turnip.toml", func(t *testing.T) {
		a, _ := tagged(t)
		disk := []byte("mb_release = \"" + mbid(1) + "\"\n\n# Evans wrote it.\n[track.\"" + a.Files[2].AudioID + "\"]\ncomposer = \"Bill Evans\"\n")
		in := input(a, disk, tag.Target{Release: mbid(1), Source: tag.FromIntent}, kindOfBlue())
		p := make_(t, in)
		record(t.Name(), p)
		assert.Zero(t, p.Intent, "the file is left alone")
		assert.Equal(t, 1, len(p.Edits))
		assert.Equal(t, []string{"Bill Evans"}, p.Edits[0].Change.Text["COMPOSER"])
		assertIdempotent(t, in, p)
	})

	t.Run("an override equal to MusicBrainz warns", func(t *testing.T) {
		a, _ := tagged(t)
		disk := []byte("mb_release = \"" + mbid(1) + "\"\n[track.\"" + a.Files[0].AudioID + "\"]\ntitle = \"So What\"\n")
		p := make_(t, input(a, disk, tag.Target{Release: mbid(1), Source: tag.FromIntent}, kindOfBlue()))
		record(t.Name(), p)
		assert.False(t, p.Changes())
		assert.Equal(t, []string{"title on 01 so what.flac = \"So What\" equals MusicBrainz; delete the line"}, p.Screen.Warnings)
	})

	t.Run("--refresh with a changed title", func(t *testing.T) {
		a, disk := tagged(t)
		in := input(a, disk, tag.Target{Release: mbid(1), Source: tag.FromIntent}, setTitle(kindOfBlue(), 2, "Freddie Freeloader (take 2)"))
		in.Refresh, in.Raw = true, []byte(`{}`)
		p := make_(t, in)
		record(t.Name(), p)
		assert.Zero(t, p.Intent, "a refresh leaves turnip.toml alone")
		assert.Equal(t, 1, len(p.Edits))
		assertIdempotent(t, in, p)
	})

	t.Run("a refresh leaves turnip.toml alone", func(t *testing.T) {
		a, _ := tagged(t)
		disk := []byte("# mine\nmb_release = \"" + mbid(1) + "\"   # the remaster\n")
		in := input(a, disk, tag.Target{Release: mbid(1), Source: tag.FromIntent}, setTitle(kindOfBlue(), 1, "So What?"))
		in.Refresh = true
		p := make_(t, in)
		record(t.Name(), p)
		assert.Zero(t, p.Intent)
		assert.Equal(t, 1, len(p.Edits))
		assertIdempotent(t, in, p)
	})
	t.Run("--refresh with nothing changed", func(t *testing.T) {
		a, disk := tagged(t)
		in := input(a, disk, tag.Target{Release: mbid(1), Source: tag.FromIntent}, kindOfBlue())
		in.Refresh = true
		p := make_(t, in)
		assert.False(t, p.Changes())
	})

	t.Run("an edited mb_release is a rematch", func(t *testing.T) {
		a, _ := tagged(t)
		disk := []byte("mb_release = \"" + mbid(1) + "\"\n[album]\ngenre = \"Jazz\"\n" +
			"[track.\"" + a.Files[0].AudioID + "\"]\ntitle = \"So What (Live)\"\n" +
			"[track.\"" + a.Files[2].AudioID + "\"]\ncomposer = \"Bill Evans\"\n")
		edited := []byte(strings.Replace(string(disk), mbid(1), mbid(2), 1))
		next := release(2, "Kind of Blue (Legacy Edition)", "Miles Davis", "So What (Live)", "Freddie Freeloader", "Blue in Green")
		in := input(a, disk, tag.Target{Release: mbid(2), Source: tag.FromIntent}, next)
		in.Text = edited
		p := make_(t, in)
		record(t.Name(), p)
		assert.Equal(t, 0, len(p.Errors))
		assert.Equal(t, string(edited), string(p.Intent), "written as edited")
		assert.Equal(t, []string{`title on 01 so what.flac = "So What (Live)" equals MusicBrainz; delete the line`}, p.Screen.Warnings)
		assertIdempotent(t, in, p)
	})
	t.Run("a local album gains a track", func(t *testing.T) {
		two := album(
			file("Into the AM.flac", "TITLE", "Into the AM", "ALBUM", "Into the AM", "ALBUMARTIST", "OVERWERK"),
			file("Daybreak.flac", "TITLE", "Daybreak", "ALBUM", "Into the AM", "ALBUMARTIST", "OVERWERK"),
		)
		first := make_(t, input(album(two.Files[0]), nil, tag.Target{Local: true, Source: tag.FromLocal}, nil))
		in := input(two, first.Intent, tag.Target{Local: true, Source: tag.FromIntent}, nil)
		p := make_(t, in)
		record(t.Name(), p)
		assert.Zero(t, p.Intent, "turnip.toml is left alone")
		assert.False(t, p.Changes(), "the new file keeps its tags")
		assert.Contains(t, p.Screen.Sections[0].Lines[0], `Daybreak.flac keeps its own tags; to change them, add [track."`)
	})
	t.Run("a local value clears a tag", func(t *testing.T) {
		a := album(file("a.flac", "TITLE", "A", "ALBUM", "X", "ALBUMARTIST", "Y", "GENRE", "Pop"))
		disk := []byte("mb_release = \"\"\n[album]\nalbum = \"X\"\nalbumartist = \"Y\"\n[track.\"" + a.Files[0].AudioID + "\"]\ntitle = \"A\"\n")
		in := input(a, disk, tag.Target{Local: true, Source: tag.FromIntent}, nil)
		p := make_(t, in)
		record(t.Name(), p)
		assert.Zero(t, p.Intent)
		assert.Equal(t, map[string][]string{"TITLE": {"A"}, "ALBUM": {"X"}, "ALBUMARTIST": {"Y"}}, p.Edits[0].Change.Text)
		assertIdempotent(t, in, p)
	})

	t.Run("files that do not fit the release", func(t *testing.T) {
		a := rip()
		a.Files[2].Tags["MUSICBRAINZ_RELEASETRACKID"] = []string{"rt-1-2"}
		a.Files[2].Values = meta.FromTags(a.Files[2].Tags)
		a.Files = append(a.Files, file("04 bonus.flac", "TITLE", "Bonus", "TRACKNUMBER", "9"))
		p := make_(t, input(a, nil, tag.Target{Release: mbid(1), Source: tag.FromFlag}, kindOfBlue()))
		record(t.Name(), p)
		assert.Equal(t, []string{
			"02 freddie.flac and 03 blue.flac claim the same release track; run turnip rename, which settles two names for one file",
			"04 bonus.flac maps to no track on the release; fix the files by hand or tag with --local",
		}, p.Errors)
		assert.NotZero(t, p.Proposed, "the editor still opens")
	})

	t.Run("a local album without a title", func(t *testing.T) {
		a := album(file("a.flac", "ALBUM", "X", "ALBUMARTIST", "Y"))
		p := make_(t, input(a, nil, tag.Target{Local: true, Source: tag.FromLocal}, nil))
		assert.Equal(t, []string{"a.flac has no title; set it in turnip.toml"}, p.Errors)
	})

	t.Run("edited text is written as typed", func(t *testing.T) {
		a, disk := tagged(t)
		head := `[track."` + a.Files[0].AudioID + `"]   # 1. So What`
		assert.Contains(t, string(disk), head)
		edited := []byte(strings.Replace(string(disk), head, head+"\n# keep this\ncomposer = \"Gil Evans\"", 1))
		in := input(a, disk, tag.Target{Release: mbid(1), Source: tag.FromIntent}, kindOfBlue())
		in.Text = edited
		p := make_(t, in)
		assert.Equal(t, string(edited), string(p.Intent))
		assert.Equal(t, 1, len(p.Edits))
		assert.Contains(t, p.Screen.Notes[0], "as edited")
	})

	golden(t, "plans.golden", out.String())
}

func TestMakeErrors(t *testing.T) {
	a := rip()
	_, err := tag.Make(input(a, []byte("mb_release = 1\n"), tag.Target{Local: true}, nil))
	var ie *intent.Error
	assert.True(t, errors.As(err, &ie))

	in := input(a, nil, tag.Target{Release: mbid(1)}, kindOfBlue())
	in.Keep = []string{"mb_trackid"}
	_, err = tag.Make(in)
	assert.Error(t, err)

	_, err = tag.Make(input(a, nil, tag.Target{Release: mbid(1)}, nil))
	assert.Error(t, err)
}

// TestExistingIntentAnswers checks that a request turnip.toml settles is
// refused with what to edit, since turnip writes the file only once.
func TestExistingIntentAnswers(t *testing.T) {
	a, disk := tagged(t)
	local := []byte("mb_release = \"\"\n")
	cases := []struct {
		name string
		in   tag.Input
		want string
	}{
		{"another release", input(a, disk, tag.Target{Release: mbid(2), Source: tag.FromFlag}, kindOfBlue()), "set mb_release in it"},
		{"local", input(a, disk, tag.Target{Local: true, Source: tag.FromLocal}, nil), "delete turnip.toml and run turnip tag --local"},
		{"released", input(a, local, tag.Target{Release: mbid(1), Source: tag.FromFlag}, kindOfBlue()), "set mb_release in it"},
	}
	keep := input(a, disk, tag.Target{Release: mbid(1), Source: tag.FromIntent}, kindOfBlue())
	keep.Keep = []string{"genre"}
	cases = append(cases, struct {
		name string
		in   tag.Input
		want string
	}{"--keep", keep, "--keep only seeds a new turnip.toml"})
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := tag.Make(c.in)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
		})
	}
}

func TestFieldsLimitWhatIsWritten(t *testing.T) {
	in := input(rip(), nil, tag.Target{Release: mbid(1), Source: tag.FromTags}, kindOfBlue())
	in.Fields = []string{"title", "album", "albumartist"}
	p := make_(t, in)
	assert.Equal(t, map[string][]string{
		"TITLE": {"So What"}, "ALBUM": {"Kind of Blue"}, "ALBUMARTIST": {"Miles Davis"},
		"MUSICBRAINZ_ALBUMID": {mbid(1)}, "MUSICBRAINZ_RELEASETRACKID": {"rt-1-1"}, "MUSICBRAINZ_TRACKID": {"rec-1"},
	}, p.Edits[0].Change.Text)
	assertIdempotent(t, in, p)
}
