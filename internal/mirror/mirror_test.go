package mirror_test

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/mirror"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tags"
	"github.com/belak/turnip/internal/testkit"
)

const (
	idA = "9f86d081884c7d659a2feaa0c55ad015"
	idB = "60303ae22b998861bce3b28f33eec1be"
)

var settings = mirror.Settings{Name: "default", Root: "/mirror", LAME: []string{"-V", "0"}, Art: config.ArtEmbed, ArtMax: 500, Quality: 90}

// track is a CD-format library file.
func track(name, id string, kv ...string) inspect.File {
	f := testkit.FileWithID(name, id, kv...)
	f.Audio = tags.Audio{Format: "FLAC", Length: 2 * time.Second, SampleRate: 44100, BitDepth: 16, Channels: 2}
	f.Size, f.ModTime = 1000, 1
	return f
}

func album() *inspect.Album {
	common := []string{"ALBUM", "Kind of Blue", "ALBUMARTIST", "Miles Davis", "DATE", "1959", "TRACKTOTAL", "2",
		"REPLAYGAIN_TRACK_GAIN", "-7.50 dB", "REPLAYGAIN_ALBUM_GAIN", "-7.10 dB"}
	return &inspect.Album{Dir: "/music/Miles Davis/Kind of Blue", Files: []inspect.File{
		track("01. So What.flac", idA, append([]string{"TITLE", "So What", "TRACKNUMBER", "1"}, common...)...),
		track("02. Freddie Freeloader.flac", idB, append([]string{"TITLE", "Freddie Freeloader", "TRACKNUMBER", "2"}, common...)...),
	}}
}

const rel = "Miles Davis/Kind of Blue"

var cover = &mirror.Image{Data: []byte("jpeg"), From: "the album's cover.jpg"}

// mirrored is the mirror file a library file becomes, as a sync leaves it.
func mirrored(f inspect.File, s mirror.Settings) mirror.DestFile {
	t := mirror.Tags(f, s.Encoder())
	d := mirror.DestFile{Dir: "/mirror/" + rel, Name: mirror.Name(f.Name), Rel: rel + "/" + mirror.Name(f.Name), Tags: t, Stat: mirror.Stat{Size: 500, ModTime: 2}}
	if s.Art == config.ArtEmbed {
		d.Front, d.Pictures = mirror.Hash(cover.Data), 1
	}
	return d
}

func input(a *inspect.Album, files ...mirror.DestFile) mirror.Input {
	art := map[string]*mirror.Image{}
	for _, f := range a.Files {
		art[f.Name] = cover
	}
	return mirror.Input{Settings: settings, Source: a, Rel: rel, Dest: &mirror.Dest{Dir: "/mirror/" + rel, Files: files}, Art: art, Cover: cover}
}

func TestTags(t *testing.T) {
	got := mirror.Tags(album().Files[0], "lame --noreplaygain -V 0")
	assert.Equal(t, map[string][]string{
		"ALBUM": {"Kind of Blue"}, "ALBUMARTIST": {"Miles Davis"}, "DATE": {"1959"}, "TITLE": {"So What"},
		"TRACKNUMBER":           {"1/2"},
		"REPLAYGAIN_TRACK_GAIN": {"-7.50 dB"}, "REPLAYGAIN_ALBUM_GAIN": {"-7.10 dB"},
		mirror.SourceTag: {idA}, mirror.EncoderTag: {"lame --noreplaygain -V 0"},
	}, got)
}

func TestMake(t *testing.T) {
	var golden strings.Builder
	record := func(name string, p *mirror.Plan) {
		var b strings.Builder
		review.Render(&b, &p.Screen, review.Options{})
		golden.WriteString("=== " + name + "\n" + b.String() + "\n")
	}
	up := func(a *inspect.Album) []mirror.DestFile {
		var out []mirror.DestFile
		for _, f := range a.Files {
			out = append(out, mirrored(f, settings))
		}
		return out
	}

	t.Run("a lossy track is copied, not encoded", func(t *testing.T) {
		a := album()
		a.Files[1].Name = "02. Freddie Freeloader.mp3"
		a.Files[1].Audio = tags.Audio{Format: "MP3", Length: 2 * time.Second, SampleRate: 44100, Channels: 2}
		p := mirror.Make(input(a))
		record(t.Name(), p)
		assert.Equal(t, 0, len(p.Errors), "lame's formats do not apply")
		assert.Equal(t, 2, len(p.Encode))
		assert.False(t, p.Encode[0].Copy)
		assert.True(t, p.Encode[1].Copy)
		assert.Equal(t, "02. Freddie Freeloader.mp3", p.Encode[1].To)
		assert.Equal(t, []string{mirror.Copied}, p.Encode[1].Change.Text[mirror.EncoderTag])
		assert.Equal(t, "encode 1, copy 1", p.Summary())

		f := mirrored(a.Files[1], settings)
		f.Tags = mirror.Tags(a.Files[1], mirror.Copied)
		in := input(a, mirrored(a.Files[0], settings), f)
		assert.False(t, mirror.Make(in).Changes(), "a copy with its tags is up to date")
		in.Settings.LAME = []string{"-V", "2"}
		p = mirror.Make(in)
		assert.Equal(t, 1, len(p.Encode), "other lame settings leave the copy alone")
		assert.False(t, p.Encode[0].Copy)
	})

	t.Run("a new album encodes every track", func(t *testing.T) {
		p := mirror.Make(input(album()))
		record(t.Name(), p)
		assert.Equal(t, 2, len(p.Encode))
		j := p.Encode[0]
		assert.Equal(t, "01. So What.mp3", j.To)
		assert.Equal(t, "new", j.Reason)
		assert.Equal(t, []string{"1/2"}, j.Change.Text["TRACKNUMBER"])
		assert.Equal(t, []string{"-7.50 dB"}, j.Change.Gain["REPLAYGAIN_TRACK_GAIN"])
		assert.Equal(t, cover.Data, j.Change.Front.Data)
		assert.False(t, j.Replace)
	})

	t.Run("an album synced before is up to date", func(t *testing.T) {
		a := album()
		p := mirror.Make(input(a, up(a)...))
		assert.False(t, p.Changes(), "%+v", p)
	})

	t.Run("a tag change retags without encoding", func(t *testing.T) {
		a := album()
		files := up(a)
		a.Files[1].Values.Set("title", "Freddie the Freeloader")
		p := mirror.Make(input(a, files...))
		record(t.Name(), p)
		assert.Equal(t, 0, len(p.Encode))
		assert.Equal(t, 1, len(p.Edits))
		e := p.Edits[0]
		assert.Equal(t, "02. Freddie Freeloader.mp3", e.Name)
		assert.Equal(t, []string{"Freddie the Freeloader"}, e.Change.Text["TITLE"])
		assert.Zero(t, e.Change.Gain, "ReplayGain is unchanged")
		assert.False(t, e.Change.Pictures)
	})

	t.Run("a renamed track moves", func(t *testing.T) {
		a := album()
		files := up(a)
		a.Files[0].Name = "01. So What (take 2).flac"
		p := mirror.Make(input(a, files...))
		record(t.Name(), p)
		assert.Equal(t, []mirror.Move{{From: "/mirror/" + rel + "/01. So What.mp3", Stat: files[0].Stat, To: "01. So What (take 2).mp3"}}, p.Moves)
		assert.Equal(t, 0, len(p.Encode)+len(p.Edits)+len(p.Remove))
	})

	t.Run("new audio replaces the file", func(t *testing.T) {
		a := album()
		files := up(a)
		a.Files[0].AudioID = "0123456789abcdef0123456789abcdef"
		p := mirror.Make(input(a, files...))
		record(t.Name(), p)
		assert.Equal(t, 1, len(p.Encode))
		assert.Equal(t, []mirror.Remove{{Name: "01. So What.mp3", Stat: files[0].Stat}}, p.Remove,
			"the old file has no track, and goes first")
		assert.False(t, p.Encode[0].Replace)
	})

	t.Run("other settings encode again in place", func(t *testing.T) {
		a := album()
		files := up(a)
		in := input(a, files...)
		in.Settings.LAME = []string{"-V", "2"}
		p := mirror.Make(in)
		record(t.Name(), p)
		assert.Equal(t, 2, len(p.Encode))
		assert.True(t, p.Encode[0].Replace)
		assert.Equal(t, files[0].Stat, p.Encode[0].ReplaceStat)
		assert.Equal(t, "settings lame --noreplaygain -V 0 -> lame --noreplaygain -V 2", p.Encode[0].Reason)
		assert.Equal(t, 0, len(p.Remove))
	})

	t.Run("reencode encodes everything", func(t *testing.T) {
		a := album()
		in := input(a, up(a)...)
		in.Settings.Reencode = true
		p := mirror.Make(in)
		assert.Equal(t, 2, len(p.Encode))
		assert.Equal(t, "--reencode", p.Encode[0].Reason)
	})

	t.Run("files the mirror did not write are left alone", func(t *testing.T) {
		a := album()
		files := up(a)
		stray := mirrored(a.Files[0], settings)
		stray.Name = "00. Gone.mp3"
		stray.Tags = maps.Clone(stray.Tags)
		stray.Tags[mirror.SourceTag] = []string{"ffffffffffffffffffffffffffffffff"}
		foreign := mirror.DestFile{Dir: "/mirror/" + rel, Name: "bonus.mp3", Tags: map[string][]string{"TITLE": {"Bonus"}}}
		in := input(a, append(files, stray, foreign)...)
		in.Dest.Other = []string{"notes.txt"}
		p := mirror.Make(in)
		record(t.Name(), p)
		assert.Equal(t, []mirror.Remove{{Name: "00. Gone.mp3", Stat: stray.Stat}}, p.Remove)
		assert.Equal(t, []string{"bonus.mp3 was not made by turnip; left alone", "notes.txt was not made by turnip; left alone"}, p.Warnings)
	})

	t.Run("a foreign file where a track goes is an error", func(t *testing.T) {
		a := album()
		foreign := mirror.DestFile{Dir: "/mirror/" + rel, Name: "01. So What.mp3", Tags: map[string][]string{"TITLE": {"So What"}}}
		p := mirror.Make(input(a, foreign))
		record(t.Name(), p)
		assert.Equal(t, []string{"01. So What.mp3 is in the mirror but was not made by turnip; move it away"}, p.Errors)
	})

	t.Run("formats and names the player cannot take are errors", func(t *testing.T) {
		a := album()
		a.Files[0].Audio.Channels = 6
		a.Files[1].Name = "02. Freddie: Freeloader?.flac"
		in := input(a)
		in.Rel = "Miles Davis/Kind of Blue."
		p := mirror.Make(in)
		record(t.Name(), p)
		assert.Equal(t, []string{
			`the album's path: "Kind of Blue." ends in a dot or space, which FAT file systems drop`,
			"01. So What.flac: 6 channels; the MP3 encoder takes mono or stereo",
			`"02. Freddie: Freeloader?.mp3" holds ':', which FAT file systems refuse`,
		}, p.Errors)
		assert.Equal(t, 0, len(p.Encode))
	})

	t.Run("names that differ only in case are an error", func(t *testing.T) {
		a := album()
		a.Files[1].Name = "01. so what.flac"
		p := mirror.Make(input(a))
		assert.Equal(t, []string{"01. So What.mp3 and 01. so what.mp3 differ only in case, which FAT file systems do not tell apart"}, p.Errors)
	})

	t.Run("a changed cover rewrites the pictures", func(t *testing.T) {
		a := album()
		in := input(a, up(a)...)
		other := &mirror.Image{Data: []byte("other"), From: "the front cover in 01. So What.flac"}
		in.Art[a.Files[0].Name] = other
		delete(in.Art, a.Files[1].Name)
		p := mirror.Make(in)
		record(t.Name(), p)
		assert.Equal(t, 2, len(p.Edits))
		assert.Equal(t, other.Data, p.Edits[0].Change.Front.Data)
		assert.True(t, p.Edits[1].Change.Pictures)
		assert.Zero(t, p.Edits[1].Change.Front, "no cover: the picture goes")
	})

	t.Run("art file writes cover.jpg and embeds nothing", func(t *testing.T) {
		a := album()
		in := input(a, up(a)...)
		in.Settings.Art = config.ArtFile
		p := mirror.Make(in)
		record(t.Name(), p)
		assert.Equal(t, cover, p.Cover)
		assert.Equal(t, 2, len(p.Edits))
		assert.Zero(t, p.Edits[0].Change.Front)

		in.Dest.Cover = mirror.Hash(cover.Data)
		for i := range in.Dest.Files {
			in.Dest.Files[i].Front, in.Dest.Files[i].Pictures = "", 0
		}
		assert.False(t, mirror.Make(in).Changes())

		in.Settings.Art = config.ArtNone
		p = mirror.Make(in)
		assert.Equal(t, []mirror.Remove{{Name: mirror.CoverName}}, p.Remove, "cover.jpg is the mirror's")
	})

	t.Run("a moved album's files move with it", func(t *testing.T) {
		a := album()
		old := up(a)
		for i := range old {
			old[i].Dir = "/mirror/Miles Davis/Kind of Blue (1959)"
		}
		in := input(a)
		in.Elsewhere = map[string][]mirror.DestFile{idA: {old[0]}, idB: {old[1]}}
		a.Files[1].Values.Set("album", "Kind of Blue (Legacy)")
		p := mirror.Make(in)
		record(t.Name(), p)
		assert.Equal(t, 0, len(p.Encode))
		assert.Equal(t, 2, len(p.Moves))
		assert.Equal(t, "/mirror/Miles Davis/Kind of Blue (1959)/01. So What.mp3", p.Moves[0].From)
		assert.Equal(t, []string{"/mirror/Miles Davis/Kind of Blue (1959)/01. So What.mp3", "/mirror/Miles Davis/Kind of Blue (1959)/02. Freddie Freeloader.mp3"}, p.Claimed)
		assert.Equal(t, 1, len(p.Edits), "and are retagged after")
		assert.Equal(t, "02. Freddie Freeloader.mp3", p.Edits[0].Name)
	})

	t.Run("a directory whose album is gone is removed", func(t *testing.T) {
		a := album()
		files := up(a)
		p := mirror.Make(mirror.Input{Settings: settings, Rel: rel, Dest: &mirror.Dest{Dir: "/mirror/" + rel, Files: files, Cover: "x"}})
		record(t.Name(), p)
		assert.Equal(t, 3, len(p.Remove))
		assert.True(t, p.Prune)

		p = mirror.Make(mirror.Input{Settings: settings, Rel: rel, Dest: &mirror.Dest{Dir: "/mirror/" + rel, Files: files, Other: []string{"notes.txt"}}})
		assert.False(t, p.Prune, "a directory with other files stays")
	})

	testkit.Golden(t, "plans.golden", golden.String())
}
