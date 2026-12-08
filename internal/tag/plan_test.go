package tag_test

import (
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tag"
	"github.com/belak/turnip/internal/testkit"
)

func kindOfBlue() *mb.Release {
	return release(1, "Kind of Blue", "Miles Davis", "So What", "Freddie Freeloader", "Blue in Green")
}

// rip is the album as Picard left it: the release ID in the tags, a title
// in the wrong case, and tags MusicBrainz does not supply.
func rip() *inspect.Album {
	common := []string{"ALBUM", "Kind Of Blue", "ALBUMARTIST", "Miles Davis", "MUSICBRAINZ_ALBUMID", testkit.MBID(1),
		"GENRE", "Jazz", "ENCODEDBY", "EAC rip", "REPLAYGAIN_TRACK_GAIN", "-6.00 dB"}
	f := func(name, n, title string) inspect.File {
		return testkit.File(name, append([]string{"TITLE", title, "TRACKNUMBER", n, "MUSICBRAINZ_RELEASETRACKID", "rt-1-" + n}, common...)...)
	}
	return album(
		f("01 so what.flac", "1", "So What"),
		f("02 freddie.flac", "2", "Freddie Freeloader"),
		f("03 blue.flac", "3", "Blue In Green"),
	)
}

func input(t *testing.T, a *inspect.Album, disk []byte, target tag.Target, r *mb.Release) tag.Input {
	t.Helper()
	cur := parse(t, a, disk, meta.TagFields())
	return tag.Input{Album: a, Disk: cur, Cur: cur, Fields: meta.TagFields(), Target: target, From: tag.FromTags, Release: r}
}

func make_(t *testing.T, in tag.Input) *tag.Plan {
	t.Helper()
	p, err := tag.Make(in)
	assert.NoError(t, err)
	return p
}

// tagged is the rip after its first tag, with the turnip.toml tag --write-toml
// writes.
func tagged(t *testing.T) (*inspect.Album, []byte) {
	t.Helper()
	in := input(t, rip(), nil, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
	p := make_(t, in)
	a, _ := applied(in.Album, nil, p)
	return a, p.Proposed
}

func setTitle(r *mb.Release, pos int, title string) *mb.Release {
	r.Media[0].Tracks[pos-1].Title = title
	return r
}

func TestChoose(t *testing.T) {
	a := rip()
	local := &intent.Intent{}
	released := &intent.Intent{Release: testkit.MBID(2)}
	cases := []struct {
		name string
		req  tag.Request
		cur  *intent.Intent
		a    *inspect.Album
		want tag.Target
		from tag.Source
		ok   bool
	}{
		{"--local", tag.Request{Local: true}, released, a, tag.Target{Local: true}, tag.FromLocal, true},
		{"--release beats turnip.toml", tag.Request{Release: testkit.MBID(3)}, released, a, tag.Target{Release: testkit.MBID(3)}, tag.FromFlag, true},
		{"turnip.toml beats tags", tag.Request{}, released, a, tag.Target{Release: testkit.MBID(2)}, tag.FromIntent, true},
		{"local turnip.toml", tag.Request{}, local, a, tag.Target{Local: true}, tag.FromIntent, true},
		{"tags", tag.Request{}, nil, a, tag.Target{Release: testkit.MBID(1)}, tag.FromTags, true},
		{"tags disagree", tag.Request{}, nil, album(a.Files[0], testkit.File("x.flac", "MUSICBRAINZ_ALBUMID", testkit.MBID(9))), tag.Target{}, "", false},
		{"no tags", tag.Request{}, nil, album(testkit.File("x.flac")), tag.Target{}, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, from, ok := tag.Choose(c.req, c.cur, c.a)
			assert.Equal(t, c.ok, ok)
			assert.Equal(t, c.want, got)
			assert.Equal(t, c.from, from)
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
		in := input(t, rip(), nil, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
		in.Fetched = true
		p := make_(t, in)
		record(t.Name(), p)
		assert.Equal(t, 0, len(p.Errors))
		assert.Equal(t, string(p.Proposed), string(p.Intent), "turnip.toml is created")
		assert.Contains(t, string(p.Proposed), `mb_release = "`+testkit.MBID(1)+`"`)
		assert.Equal(t, 3, len(p.Edits))
		for _, e := range p.Edits {
			assert.Zero(t, e.Change.Gain, "tag leaves ReplayGain alone")
			assert.False(t, e.Change.Pictures)
			assert.Equal(t, []string{"Miles Davis"}, e.Change.Text["ALBUMARTIST"])
			assert.Zero(t, e.Change.Text["GENRE"])
		}
		assertIdempotent(t, in, p)
	})

	t.Run("--keep seeds genre", func(t *testing.T) {
		in := input(t, rip(), nil, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
		in.Keep = []string{"genre"}
		p := make_(t, in)
		record(t.Name(), p)
		assert.Contains(t, string(p.Intent), "[album]\ngenre = \"Jazz\"\n")
		assert.Equal(t, []string{"Jazz"}, p.Edits[0].Change.Text["GENRE"])
		assertIdempotent(t, in, p)
	})

	t.Run("a sparse hand-written turnip.toml", func(t *testing.T) {
		a, _ := tagged(t)
		disk := []byte("mb_release = \"" + testkit.MBID(1) + "\"\n\n# Evans wrote it.\n[track.\"" + a.Files[2].AudioID + "\"]\ncomposer = \"Bill Evans\"\n")
		in := input(t, a, disk, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
		p := make_(t, in)
		record(t.Name(), p)
		assert.Zero(t, p.Intent, "the file is left alone")
		assert.Equal(t, 1, len(p.Edits))
		assert.Equal(t, []string{"Bill Evans"}, p.Edits[0].Change.Text["COMPOSER"])
		assertIdempotent(t, in, p)
	})

	t.Run("a short title with the full one in a comment", func(t *testing.T) {
		a, _ := tagged(t)
		disk := []byte("mb_release = \"" + testkit.MBID(1) + "\"\n[track.\"" + a.Files[0].AudioID + "\"]\ntitle = \"Medley 1\"\ncomment = \"So What / Blue in Green\"\n")
		in := input(t, a, disk, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
		p := make_(t, in)
		record(t.Name(), p)
		assert.Equal(t, 1, len(p.Edits))
		assert.Equal(t, []string{"Medley 1"}, p.Edits[0].Change.Text["TITLE"])
		assert.Equal(t, []string{"So What / Blue in Green"}, p.Edits[0].Change.Text["COMMENT"])
		assertIdempotent(t, in, p)
	})

	t.Run("an override equal to MusicBrainz warns", func(t *testing.T) {
		a, _ := tagged(t)
		disk := []byte("mb_release = \"" + testkit.MBID(1) + "\"\n[track.\"" + a.Files[0].AudioID + "\"]\ntitle = \"So What\"\n")
		p := make_(t, input(t, a, disk, tag.Target{Release: testkit.MBID(1)}, kindOfBlue()))
		record(t.Name(), p)
		assert.False(t, p.Changes())
		assert.Equal(t, []string{"title on 01 so what.flac = \"So What\" equals MusicBrainz; delete the line"}, p.Screen.Warnings)
	})

	t.Run("--refresh with a changed title", func(t *testing.T) {
		a, disk := tagged(t)
		in := input(t, a, disk, tag.Target{Release: testkit.MBID(1)}, setTitle(kindOfBlue(), 2, "Freddie Freeloader (take 2)"))
		in.Refresh, in.Fetched = true, true
		p := make_(t, in)
		record(t.Name(), p)
		assert.Zero(t, p.Intent, "a refresh leaves turnip.toml alone")
		assert.Equal(t, 1, len(p.Edits))
		assertIdempotent(t, in, p)
	})

	t.Run("a refresh leaves turnip.toml alone", func(t *testing.T) {
		a, _ := tagged(t)
		disk := []byte("# mine\nmb_release = \"" + testkit.MBID(1) + "\"   # the remaster\n")
		in := input(t, a, disk, tag.Target{Release: testkit.MBID(1)}, setTitle(kindOfBlue(), 1, "So What?"))
		in.Refresh = true
		p := make_(t, in)
		record(t.Name(), p)
		assert.Zero(t, p.Intent)
		assert.Equal(t, 1, len(p.Edits))
		assertIdempotent(t, in, p)
	})
	t.Run("--refresh with nothing changed", func(t *testing.T) {
		a, disk := tagged(t)
		in := input(t, a, disk, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
		in.Refresh = true
		p := make_(t, in)
		assert.False(t, p.Changes())
	})

	t.Run("an edited mb_release is a rematch", func(t *testing.T) {
		a, _ := tagged(t)
		disk := []byte("mb_release = \"" + testkit.MBID(1) + "\"\n[album]\ngenre = \"Jazz\"\n" +
			"[track.\"" + a.Files[0].AudioID + "\"]\ntitle = \"So What (Live)\"\n" +
			"[track.\"" + a.Files[2].AudioID + "\"]\ncomposer = \"Bill Evans\"\n")
		edited := []byte(strings.Replace(string(disk), testkit.MBID(1), testkit.MBID(2), 1))
		next := release(2, "Kind of Blue (Legacy Edition)", "Miles Davis", "So What (Live)", "Freddie Freeloader", "Blue in Green")
		in := input(t, a, disk, tag.Target{Release: testkit.MBID(2)}, next)
		in.Cur = parse(t, a, edited, in.Fields)
		p := make_(t, in)
		record(t.Name(), p)
		assert.Equal(t, 0, len(p.Errors))
		labelled := strings.NewReplacer(
			a.Files[0].AudioID+"\"]\n", a.Files[0].AudioID+"\"]   # 1. So What (Live)\n",
			a.Files[2].AudioID+"\"]\n", a.Files[2].AudioID+"\"]   # 3. Blue in Green\n",
		).Replace(string(edited))
		assert.Equal(t, labelled, string(p.Intent), "written as edited, with each table labelled")
		assert.Equal(t, []string{`title on 01 so what.flac = "So What (Live)" equals MusicBrainz; delete the line`}, p.Screen.Warnings)
		assertIdempotent(t, in, p)
	})
	t.Run("a local album gains a track", func(t *testing.T) {
		two := album(
			testkit.File("Into the AM.flac", "TITLE", "Into the AM", "ALBUM", "Into the AM", "ALBUMARTIST", "OVERWERK"),
			testkit.File("Daybreak.flac", "TITLE", "Daybreak", "ALBUM", "Into the AM", "ALBUMARTIST", "OVERWERK"),
		)
		first := make_(t, input(t, album(two.Files[0]), nil, tag.Target{Local: true}, nil))
		in := input(t, two, first.Intent, tag.Target{Local: true}, nil)
		p := make_(t, in)
		record(t.Name(), p)
		assert.Zero(t, p.Intent, "turnip.toml is left alone")
		assert.False(t, p.Changes(), "the new file keeps its tags")
		assert.Contains(t, p.Screen.Sections[0].Lines[0], `Daybreak.flac: keeps its own tags; e adds a table for it, or turnip inspect '/music/Miles Davis/Kind of Blue/Daybreak.flac' prints one`)
		// The editor offers the new file a table at the end, with only the
		// values [album] does not give.
		assert.Equal(t, string(first.Intent), string(p.Current))
		assert.Equal(t, string(first.Intent)+"\n# files with no table; delete any you don't want\n"+
			`[track."`+two.Files[1].AudioID+`"]   # Daybreak`+"\n"+`title = "Daybreak"`+"\n", string(p.Proposed))
	})
	t.Run("a local value clears a tag", func(t *testing.T) {
		a := album(testkit.File("a.flac", "TITLE", "A", "ALBUM", "X", "ALBUMARTIST", "Y", "GENRE", "Pop"))
		disk := []byte("mb_release = \"\"\n[album]\nalbum = \"X\"\nalbumartist = \"Y\"\n[track.\"" + a.Files[0].AudioID + "\"]\ntitle = \"A\"\n")
		in := input(t, a, disk, tag.Target{Local: true}, nil)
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
		a.Files = append(a.Files, testkit.File("04 bonus.flac", "TITLE", "Bonus", "TRACKNUMBER", "9"))
		in := input(t, a, nil, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
		in.From = tag.FromFlag
		p := make_(t, in)
		record(t.Name(), p)
		assert.Equal(t, []string{
			"02 freddie.flac and 03 blue.flac claim the same release track; remove the duplicate or fix its MUSICBRAINZ_RELEASETRACKID",
			"04 bonus.flac maps to no track on the release; fix the files by hand or tag with --local",
		}, p.Errors)
		assert.NotZero(t, p.Proposed, "the editor still opens")
	})

	t.Run("a file far from its track's duration maps by number", func(t *testing.T) {
		a := rip()
		for i := range a.Files {
			delete(a.Files[i].Tags, "MUSICBRAINZ_RELEASETRACKID")
			a.Files[i].Values = meta.FromTags(a.Files[i].Tags)
		}
		a.Files[1].Audio.Length = 10 * time.Second
		in := input(t, a, nil, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
		in.Tolerance = 3 * time.Second
		p := make_(t, in)
		record(t.Name(), p)
		assert.Equal(t, 0, len(p.Errors), "%q", p.Errors)
		assert.Equal(t, []string{"rt-1-2"}, p.Edits[1].Change.Text["MUSICBRAINZ_RELEASETRACKID"])
	})

	t.Run("a local album without a title", func(t *testing.T) {
		a := album(testkit.File("a.flac", "ALBUM", "X", "ALBUMARTIST", "Y"))
		p := make_(t, input(t, a, nil, tag.Target{Local: true}, nil))
		assert.Equal(t, []string{"a.flac has no title; set it in turnip.toml"}, p.Errors)
	})

	t.Run("edited text is written as typed", func(t *testing.T) {
		a, disk := tagged(t)
		head := `[track."` + a.Files[0].AudioID + `"]   # 1. So What`
		assert.Contains(t, string(disk), head)
		edited := []byte(strings.Replace(string(disk), head, head+"\n# keep this\ncomposer = \"Gil Evans\"", 1))
		in := input(t, a, disk, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
		in.Cur = parse(t, a, edited, in.Fields)
		p := make_(t, in)
		assert.Equal(t, string(edited), string(p.Intent))
		assert.Equal(t, 1, len(p.Edits))
		assert.Equal(t, []review.Step{{Phase: "write", Action: "turnip.toml (as edited)"}}, p.IntentSteps())
	})

	t.Run("other spellings of written fields", func(t *testing.T) {
		a := album(testkit.File("01 adventure.flac", "TITLE", "Adventure", "TRACKNUMBER", "1", "ALBUM", "FEZ",
			"ALBUM ARTIST", "Disasterpeace", "ALBUM_ARTIST", "Disasterpeace", "YEAR", "2012",
			"DISCNUMBER", "1", "DISCC", "1", "TOTALDISCS", "1"))
		p := make_(t, input(t, a, nil, tag.Target{Local: true}, nil))
		record(t.Name(), p)
		assert.Equal(t, 0, len(p.Errors), "%q", p.Errors)
		text := p.Edits[0].Change.Text
		assert.Equal(t, []string{"Disasterpeace"}, text["ALBUMARTIST"], "read from ALBUM ARTIST")
		assert.Equal(t, []string{"2012"}, text["DATE"], "read from YEAR")
		out := screen(p)
		assert.NotContains(t, out, "ALBUM ARTIST", "the same value under another spelling is no change")
		assert.NotContains(t, out, "YEAR")
		all := screenAll(p)
		assert.Contains(t, all, "ALBUM ARTIST, ALBUM_ARTIST: Disasterpeace (same as ALBUMARTIST)\n")
		assert.Contains(t, all, "YEAR: 2012 (same as DATE)\n")
		assert.Contains(t, all, "DISCC, TOTALDISCS: 1 (same as DISCTOTAL)\n")
	})

	t.Run("a false flag means no tag", func(t *testing.T) {
		a := rip()
		for i, f := range a.Files {
			f.Tags["COMPILATION"] = []string{"0"}
			a.Files[i].Values = meta.FromTags(f.Tags)
		}
		p := make_(t, input(t, a, nil, tag.Target{Release: testkit.MBID(1)}, kindOfBlue()))
		assert.NotContains(t, screen(p), "COMPILATION")
		assert.Contains(t, screenAll(p), "COMPILATION: 0 (same as unset)\n")
	})

	t.Run("another spelling's value is the field's old value", func(t *testing.T) {
		a := rip()
		for i, f := range a.Files {
			f.Tags["YEAR"] = []string{"1959"}
			a.Files[i].Values = meta.FromTags(f.Tags)
		}
		p := make_(t, input(t, a, nil, tag.Target{Release: testkit.MBID(1)}, kindOfBlue()))
		out := screen(p)
		assert.Contains(t, out, "  DATE: 1959 (YEAR) -> 1997\n")
		assert.NotContains(t, out, "YEAR:")
	})

	t.Run("a pregap track is track 0", func(t *testing.T) {
		a := album(
			testkit.File("00 hidden.flac", "TITLE", "hidden", "TRACKNUMBER", "0"),
			testkit.File("01 song1.flac", "TITLE", "Song 1", "TRACKNUMBER", "1"),
			testkit.File("02 song2.flac", "TITLE", "Song 2", "TRACKNUMBER", "2"),
		)
		in := input(t, a, nil, tag.Target{Release: testkit.MBID(1)}, testkit.Release(1, testkit.ReleaseOpts{Tracks: 2, Pregap: true}))
		in.From = tag.FromFlag
		p := make_(t, in)
		record(t.Name(), p)
		assert.Equal(t, 0, len(p.Errors), "%q", p.Errors)
		hidden := p.Edits[0]
		assert.Equal(t, "00 hidden.flac", hidden.Name)
		assert.Equal(t, []string{"0"}, hidden.Change.Text["TRACKNUMBER"])
		assert.Equal(t, []string{"2"}, hidden.Change.Text["TRACKTOTAL"], "MusicBrainz does not count the pregap track")
		assert.Equal(t, []string{"rt-1-0"}, hidden.Change.Text["MUSICBRAINZ_RELEASETRACKID"])
		assert.Equal(t, string(p.Proposed), string(p.Intent), "turnip.toml is created")
		assert.Contains(t, string(p.Proposed), "]   # 0. Hidden\n")
		assertIdempotent(t, in, p)
	})

	testkit.Golden(t, "plans.golden", out.String())
}

// TestKeepMultiLine seeds a field whose value differs per track and spans
// lines.
func TestKeepMultiLine(t *testing.T) {
	a := rip()
	for i := range a.Files {
		n := string(rune('1' + i))
		a.Files[i].Tags["LYRICS"] = []string{"la la\nla " + n}
		a.Files[i].Values = meta.FromTags(a.Files[i].Tags)
	}
	in := input(t, a, nil, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
	in.Keep = []string{"lyrics"}
	p := make_(t, in)
	assert.Contains(t, string(p.Intent), "lyrics = \"\"\"\nla la\nla 2\"\"\"")
	assert.Equal(t, []string{"la la\nla 2"}, p.Edits[1].Change.Text["LYRICS"])
	assertIdempotent(t, in, p)
}

func TestMakeErrors(t *testing.T) {
	a := rip()
	in := input(t, a, nil, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
	in.Keep = []string{"mb_trackid"}
	_, err := tag.Make(in)
	assert.Error(t, err)

	_, err = tag.Make(input(t, a, nil, tag.Target{Release: testkit.MBID(1)}, nil))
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
		{"another release", input(t, a, disk, tag.Target{Release: testkit.MBID(2)}, kindOfBlue()), "set mb_release in it"},
		{"local", input(t, a, disk, tag.Target{Local: true}, nil), "delete turnip.toml and run turnip tag --local"},
		{"released", input(t, a, local, tag.Target{Release: testkit.MBID(1)}, kindOfBlue()), "set mb_release in it"},
	}
	keep := input(t, a, disk, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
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
	in := input(t, rip(), nil, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
	in.Fields = []string{"title", "album", "albumartist"}
	p := make_(t, in)
	assert.Equal(t, map[string][]string{
		"TITLE": {"So What"}, "ALBUM": {"Kind of Blue"}, "ALBUMARTIST": {"Miles Davis"},
		"MUSICBRAINZ_ALBUMID": {testkit.MBID(1)}, "MUSICBRAINZ_RELEASETRACKID": {"rt-1-1"}, "MUSICBRAINZ_TRACKID": {"rec-1"},
	}, p.Edits[0].Change.Text)
	assertIdempotent(t, in, p)
}

// TestReleaseLine checks how the screen says where the release came from:
// a fetch counts as a refresh when asked for, or when the album already
// names the release and the cache had lost it.
func TestReleaseLine(t *testing.T) {
	other := release(2, "Kind of Blue", "Miles Davis", "So What", "Freddie Freeloader", "Blue in Green")
	cases := []struct {
		name             string
		target           *mb.Release
		fetched, refresh bool
		want             string
	}{
		{"cached", kindOfBlue(), false, false, "from tags"},
		{"fetched, named by the tags", kindOfBlue(), true, false, "from tags, refreshed"},
		{"fetched, named by nothing", other, true, false, "from --release, fetched"},
		{"--refresh", kindOfBlue(), true, true, "from tags, refreshed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := input(t, rip(), nil, tag.Target{Release: c.target.ID}, c.target)
			if c.target.ID != testkit.MBID(1) {
				in.From = tag.FromFlag
			}
			in.Fetched, in.Refresh = c.fetched, c.refresh
			p := make_(t, in)
			assert.Equal(t, "release: "+c.target.ID+" ("+c.want+")", p.Screen.Lines[0])
		})
	}
}

// TestAlbumSettings checks that turnip.toml's featured_artists and
// duration_tolerance override the config's for one album.
func TestAlbumSettings(t *testing.T) {
	featured := func(t *testing.T, config, toml string) map[string][]string {
		t.Helper()
		r := kindOfBlue()
		r.Media[0].Tracks[0].ArtistCredit = append(testkit.Credit("Miles Davis"), testkit.Credit("Bill Evans")...)
		r.Media[0].Tracks[0].ArtistCredit[0].JoinPhrase = " feat. "
		in := input(t, rip(), []byte("mb_release = \""+testkit.MBID(1)+"\"\n"+toml), tag.Target{Release: testkit.MBID(1)}, r)
		in.FeaturedArtists = config
		p := make_(t, in)
		assertIdempotent(t, in, p)
		return p.Edits[0].Change.Text
	}

	text := featured(t, meta.FeaturedInTitle, "")
	assert.Equal(t, []string{"So What (feat. Bill Evans)"}, text["TITLE"])
	assert.Equal(t, []string{"Miles Davis"}, text["ARTIST"])

	text = featured(t, meta.FeaturedInTitle, "featured_artists = \"none\"\n")
	assert.Equal(t, []string{"So What"}, text["TITLE"])
	assert.Equal(t, []string{"Miles Davis"}, text["ARTIST"])

	text = featured(t, meta.FeaturedNone, "featured_artists = \"artist\"\n")
	assert.Equal(t, []string{"So What"}, text["TITLE"])
	assert.Equal(t, []string{"Miles Davis feat. Bill Evans"}, text["ARTIST"])

	flagged := func(config time.Duration, toml string) bool {
		a := rip()
		a.Files[1].Audio.Length = 10 * time.Second
		in := input(t, a, []byte("mb_release = \""+testkit.MBID(1)+"\"\n"+toml), tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
		in.Tolerance = config
		return strings.Contains(screen(make_(t, in)), "more than")
	}
	assert.True(t, flagged(3*time.Second, ""))
	assert.False(t, flagged(3*time.Second, "duration_tolerance = \"20s\"\n"))
	assert.True(t, flagged(20*time.Second, "duration_tolerance = \"1s\"\n"))
}

// TestPathOverrides passes turnip.toml's path values on for rename, and
// writes none of them as tags.
func TestPathOverrides(t *testing.T) {
	in := input(t, rip(), []byte("mb_release = \""+testkit.MBID(1)+"\"\n[album]\npath.album = \"Blue\"\n"), tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
	p := make_(t, in)
	assertIdempotent(t, in, p)
	assert.Equal(t, meta.Layer{"album": {"Blue"}}, p.Paths[0])
	assert.Equal(t, "Kind of Blue", p.Effective[0].Get("album"))
}

// TestReference labels each table with its file's name after fix, and
// lists what each field resolves to for the editor.
func TestReference(t *testing.T) {
	r, err := paths.New(config.Default().Paths)
	assert.NoError(t, err)
	a := rip()
	toml := "mb_release = \"" + testkit.MBID(1) + "\"\n[album]\ngenre = \"Jazz\"\npath.album = \"KoB\"\n" +
		"[track.\"" + a.Files[2].AudioID + "\"]\ntitle = \"Blue\"\n"
	in := input(t, a, []byte(toml), tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
	in.Paths = r
	p := make_(t, in)
	album := p.Hints[0]
	assert.Equal(t, "", album.Key)
	assert.Equal(t, "Miles Davis/KoB (1997)/", album.Label)
	field := func(tb intent.RefTable, name string) intent.RefField {
		for _, f := range tb.Fields {
			if f.Name == name {
				return f
			}
		}
		t.Fatalf("no %s in %+v", name, tb)
		return intent.RefField{}
	}
	assert.Equal(t, intent.RefField{Name: "genre", Value: []string{"Jazz"}, Set: true, HasBase: true}, field(album, "genre"))
	assert.Equal(t, intent.RefField{Name: "path.album", Value: []string{"KoB"}, Set: true}, field(album, "path.album"))
	assert.Equal(t, intent.RefField{Name: "album", Value: []string{"Kind of Blue"}}, field(album, "album"))

	assert.Equal(t, 4, len(p.Hints), "[album] and a table per file")
	blue := p.Hints[3]
	assert.Equal(t, a.Files[2].AudioID, blue.Key)
	assert.Equal(t, "03. Blue.flac", blue.Label)
	assert.Equal(t, intent.RefField{Name: "title", Value: []string{"Blue"}, Set: true, Base: []string{"Blue in Green"}, HasBase: true}, field(blue, "title"))
	assert.Equal(t, []string{"composer", "lyrics", "comment"}, blue.Also)

	created := input(t, rip(), nil, tag.Target{Release: testkit.MBID(1)}, kindOfBlue())
	created.Paths = r
	created.Keep = []string{"genre"}
	p = make_(t, created)
	assert.Contains(t, string(p.Intent), "[track.\""+a.Files[2].AudioID+"\"]   # 03. Blue in Green.flac\n")
}

// TestDiscNumberShown checks that DISCNUMBER is bookkeeping on a one-disc
// album, counted but not listed, and shown on a multi-disc one.
func TestDiscNumberShown(t *testing.T) {
	one := make_(t, input(t, rip(), nil, tag.Target{Release: testkit.MBID(1)}, kindOfBlue()))
	assert.NotContains(t, screen(one), "DISCNUMBER")
	assert.Contains(t, screenAll(one), "DISCNUMBER: + 1")
	assert.Contains(t, screen(one), "ids", "it is still written")

	r := kindOfBlue()
	m := r.Media[0]
	m.Position, m.Tracks = 2, []mb.Track{m.Tracks[0]}
	m.Tracks[0].ID, m.Tracks[0].Position = "rt-1-4", 1
	r.Media = append(r.Media, m)
	two := make_(t, input(t, rip(), nil, tag.Target{Release: testkit.MBID(1)}, r))
	assert.Contains(t, screen(two), "DISCNUMBER: + 1")
}
