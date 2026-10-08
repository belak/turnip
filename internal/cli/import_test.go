package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/tags"
)

func TestWritersNeedRootAndMode(t *testing.T) {
	e := newEnv(t)
	e.album(t, "Artist/Album (2000)", albumOpts{})

	code, _, stderr := e.cmd(t, "import", e.master)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "not a terminal; pass --dry-run")

	code, _, stderr = e.cmd(t, "import", "--dry-run", "--apply", e.master)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "mutually exclusive")

	code, _, stderr = e.cmd(t, "import", "--dry-run", e.master)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "doctor --init-root")

	code, _, stderr = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "doctor --init-root")

	e.initRoot(t)
	code, _, stderr = e.cmd(t, "import", "--dry-run", e.dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "contains the master root")
}

func TestImportDryRunChangesNothing(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	e.album(t, "Artist/Album (2000)", albumOpts{beets: true, extra: []string{"COMMENT", "ripped"}})
	fixture.WriteJPEG(t, filepath.Join(e.master, "Artist/Album (2000)/Folder.jpg"), 300, 300)
	fixture.WriteFile(t, filepath.Join(e.master, "Artist/Album (2000)/rip.log"), []byte("log"))
	fixture.WriteFile(t, filepath.Join(e.master, "Artist/Album (2000)/list.m3u"), []byte("x"))
	before := e.snapshot(t)

	code, stdout, stderr := e.cmd(t, "import", "--dry-run", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	for _, want := range []string{
		"== Artist/Album (2000)",
		`retag     -ALBUM ARTIST "Artist"  (all 2 track(s))`,
		`retag     -COMMENT "ripped"  (all 2 track(s))`,
		`retag     -TRACK "1"  (01. Song 1.flac)`,
		`retag     -TRACK "2"  (02. Song 2.flac)`,
		`retag     +DISCTOTAL "1"  (all 2 track(s))`,
		"measure   ReplayGain for 2 track(s)",
		"cover     Artist/Album (2000)/Folder.jpg -> Artist/Album (2000)/cover.jpg",
		"cover     from Folder.jpg",
		"sidecar   rip.log",
		"left      list.m3u (excluded): not catalogued, left in place",
		"1 album(s) proposed: 0 imported",
	} {
		assert.Contains(t, stdout, want)
	}
	assert.Equal(t, before, e.snapshot(t))

	code, stdout, _ = e.cmd(t, "status")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "catalog: 0 album(s)")
}

func TestImportApplySkipsAsIs(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	e.album(t, "Artist/Album (2000)", albumOpts{})
	before := e.snapshot(t)
	code, stdout, _ := e.cmd(t, "import", "--apply", e.master)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stdout, "skipped: no MusicBrainz release ID match")
	assert.Equal(t, before, e.snapshot(t))
}

func TestImportInPlace(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	dir := "Artist/Album (2000)"
	tracks := e.album(t, dir, albumOpts{beets: true, extra: []string{"UNSYNCEDLYRICS", "la la"}})
	fixture.WriteJPEG(t, filepath.Join(e.master, dir, "Folder.jpg"), 1600, 1600)
	fixture.WriteFile(t, filepath.Join(e.master, dir, "rip.log"), []byte("log"))
	fixture.WriteFile(t, filepath.Join(e.master, dir, "01. Song 1.lrc"), []byte("[00:00]la"))
	fixture.WriteFile(t, filepath.Join(e.master, dir, "list.m3u"), []byte("x"))
	fixture.WriteJPEG(t, filepath.Join(e.master, ".turnip", "staging", "junk", "x.flac"), 2, 2)

	code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "imported Artist/Album (2000)")
	assert.Equal(t, 0, len(e.staging(t)), "staging cleared")

	got := e.readTags(t, tracks[0])
	assert.Equal(t, []string{"la la"}, got["LYRICS"])
	for _, gone := range []string{"ALBUM ARTIST", "DISC", "TRACK", "YEAR", "UNSYNCEDLYRICS"} {
		_, ok := got[gone]
		assert.False(t, ok, "%s not stripped", gone)
	}
	assert.Equal(t, []string{"2"}, got["TRACKTOTAL"])
	assert.Equal(t, []string{"1"}, got["DISCTOTAL"])
	assert.NotEqual(t, []string{"-7.00 dB"}, got["REPLAYGAIN_TRACK_GAIN"])
	assert.True(t, strings.HasSuffix(got["REPLAYGAIN_ALBUM_GAIN"][0], " dB"))

	// The cover is renamed and resized, and embedded from that file.
	assert.False(t, e.exists(filepath.Join(dir, "Folder.jpg")))
	data, err := os.ReadFile(filepath.Join(e.master, dir, "cover.jpg"))
	assert.NoError(t, err)
	info, err := art.Inspect(data)
	assert.NoError(t, err)
	assert.Equal(t, 1200, info.Width)
	f, err := tags.Read(filepath.Join(e.master, tracks[0]))
	assert.NoError(t, err)
	assert.Equal(t, "Front Cover", f.Images[0].Type)
	assert.Equal(t, 500, f.Images[0].Width)
	for _, keep := range []string{"rip.log", "01. Song 1.lrc", "list.m3u"} {
		assert.True(t, e.exists(filepath.Join(dir, keep)), keep)
	}

	// Already catalogued: nothing to do, exit 0.
	code, stdout, _ = e.answer(t, "", "import", e.master)
	assert.Equal(t, exitOK, code, stdout)
	assert.Contains(t, stdout, "no changes (1 album(s) already catalogued)")

	// A reconcile finds nothing and arms the gate.
	code, stdout, stderr = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "no changes")

	code, stdout, _ = e.cmd(t, "status")
	assert.Equal(t, exitOK, code)
	for _, want := range []string{"config gate: clear", "catalog: 1 album(s), 2 track(s)", "as-is: 1 album(s)"} {
		assert.Contains(t, stdout, want)
	}
	assert.NotContains(t, stdout, "out of date")
}

func TestImportSkipLeavesNoTrace(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	e.album(t, "Artist/Album (2000)", albumOpts{beets: true})
	before := e.snapshot(t)
	code, stdout, _ := e.answer(t, "s\n", "import", e.master)
	assert.Equal(t, exitOK, code, stdout)
	assert.Equal(t, before, e.snapshot(t))
	_, stdout, _ = e.cmd(t, "status")
	assert.Contains(t, stdout, "catalog: 0 album(s)")
}

func TestImportMultiDiscAndSuffix(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	e.album(t, "Band/Big Set (1999)", albumOpts{artist: "Band", title: "Big Set", date: "1999", tracks: 4, discs: 2})
	fixture.WriteFile(t, filepath.Join(e.master, "Band/Big Set (1999)/CD1/rip.log"), []byte("log"))
	e.album(t, "Artist/Same (2014) [2014]", albumOpts{title: "Same", date: "2014", tone: 900})
	e.album(t, "Artist/Same (2014)", albumOpts{title: "Same", date: "2014", tone: 1200})

	code, stdout, stderr := e.answer(t, "i\ni\ni\n", "import", e.master)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	for _, want := range []string{"1.01. Song 1.flac", "2.02. Song 4.flac"} {
		assert.True(t, e.exists(filepath.Join("Band/Big Set (1999)", want)), want)
	}
	// Emptied disc directories are removed; one with a sidecar stays.
	assert.False(t, e.exists("Band/Big Set (1999)/CD2"))
	assert.True(t, e.exists("Band/Big Set (1999)/CD1/rip.log"))
	assert.True(t, e.exists("Artist/Same (2014) [2014]/01. Song 1.flac"))
	assert.True(t, e.exists("Artist/Same (2014)/01. Song 1.flac"))
}

func TestImportCover(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, e *env, dir string)
		cover   string
		noCover bool
	}{
		{
			name: "descriptive name gets no cover",
			setup: func(t *testing.T, e *env, dir string) {
				fixture.WriteJPEG(t, filepath.Join(e.master, dir, "Album - Front.jpg"), 100, 100)
			},
			noCover: true,
		},
		{
			name:  "embedded art is extracted",
			setup: func(t *testing.T, e *env, dir string) {},
			cover: "cover.jpg",
		},
		{
			name: "png stays png",
			setup: func(t *testing.T, e *env, dir string) {
				fixture.WriteFile(t, filepath.Join(e.master, dir, "FRONT.png"), fixture.PNG(t, 300, 300))
			},
			cover: "cover.png",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			e.initRoot(t)
			dir := "Artist/Album (2000)"
			o := albumOpts{}
			if !tt.noCover && tt.cover == "cover.jpg" {
				o.cover = 64
			}
			tracks := e.album(t, dir, o)
			tt.setup(t, e, dir)

			code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
			assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
			f, err := tags.Read(filepath.Join(e.master, tracks[0]))
			assert.NoError(t, err)
			if tt.noCover {
				assert.Contains(t, stdout, "cover     none found")
				assert.Equal(t, -1, f.FrontIndex)
				_, stdout, _ = e.cmd(t, "status", "--art")
				assert.Contains(t, stdout, "no art: "+dir)
				return
			}
			assert.True(t, e.exists(filepath.Join(dir, tt.cover)), stdout)
			assert.NotEqual(t, -1, f.FrontIndex)

			// Applying the policy again rewrites nothing.
			before := e.snapshot(t)
			code, stdout, _ = e.cmd(t, "reconcile", "--apply")
			assert.Equal(t, exitOK, code, stdout)
			assert.Contains(t, stdout, "no changes")
			assert.Equal(t, before, e.snapshot(t))
		})
	}
}

func TestImportCollision(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	e.album(t, "One", albumOpts{artist: "Artist", title: "Album"})
	e.album(t, "Two", albumOpts{artist: "artist", title: "album", tone: 1300})

	code, stdout, _ := e.cmd(t, "import", "--dry-run", e.master)
	assert.Equal(t, exitFailure, code, stdout)
	assert.Contains(t, stdout, "artist/album (2000) collides with the album at One; an edition suffix is needed")

	// Once the first is imported, the second collides with the catalog.
	code, stdout, _ = e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitFailure, code, stdout)
	assert.Contains(t, stdout, "imported One")
	assert.Contains(t, stdout, "collides with the album at Artist/Album (2000)")
}
