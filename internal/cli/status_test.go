package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/fixture"
)

func TestScan(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	e.album(t, "New/Thing (2001)", albumOpts{artist: "New", title: "Thing", tone: 1700})
	fixture.FLAC{}.Write(t, filepath.Join(e.master, ".turnip", "hidden", "01.flac"))
	e.metaflac(t, tracks[0], "--set-tag=COMMENT=hi")

	code, stdout, stderr := e.cmd(t, "doctor", "--scan")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "uncatalogued: New/Thing (2001) (2 audio file(s))")
	assert.Contains(t, stdout, "changed: "+tracks[0]+" (tags)")
	assert.NotContains(t, stdout, ".turnip")

	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "scan: last doctor --scan just now (complete)")
	assert.Contains(t, status, "1 uncatalogued album director(ies)")
	// The scan refreshed the observation, so status sees the conflict.
	assert.Contains(t, status, "conflicts: 1 track(s)")

	// A missing file is recorded by a complete scan.
	assert.NoError(t, os.Remove(filepath.Join(e.master, tracks[1])))
	_, stdout, _ = e.cmd(t, "doctor", "--scan")
	assert.Contains(t, stdout, "missing: "+tracks[1])

	// An incomplete scan records nothing as missing. Root reads anything,
	// so CI containers running as root skip this part.
	if os.Geteuid() == 0 {
		return
	}
	locked := filepath.Join(e.master, "Locked")
	assert.NoError(t, os.Mkdir(locked, 0o000))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	code, stdout, _ = e.cmd(t, "doctor", "--scan")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stdout, "incomplete; nothing recorded as missing")
	assert.NotContains(t, stdout, "missing: ")
	_, status, _ = e.cmd(t, "status")
	assert.Contains(t, status, "incomplete, so nothing was recorded as missing")
	assert.NotContains(t, status, "missing file(s)")
}

func TestScanUnmountedRoot(t *testing.T) {
	e, _ := imported(t, albumOpts{})
	assert.NoError(t, os.RemoveAll(filepath.Join(e.master, ".turnip")))
	code, _, stderr := e.cmd(t, "doctor", "--scan")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "not scanning")
	code, stdout, _ := e.cmd(t, "doctor")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stdout, "FAIL  marker")
	code, _, stderr = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "has no marker")
}

func TestInitRoot(t *testing.T) {
	e := newEnv(t)
	mp3 := filepath.Join(e.dir, "mp3")
	assert.NoError(t, os.Mkdir(mp3, 0o755))
	e.writeConfig(t, "[profiles.mp3]\nroot = \""+mp3+"\"\n")

	code, stdout, _ := e.cmd(t, "doctor", "--init-root", e.master)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "library.master: created master root")
	code, stdout, _ = e.cmd(t, "doctor", "--init-root", mp3)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "profiles.mp3.root: created profile:mp3 root")
	code, stdout, _ = e.cmd(t, "doctor", "--init-root", e.master)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "already initialized")

	code, _, stderr := e.cmd(t, "doctor", "--init-root", e.dir)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "not a configured root")

	// Recovery: a fresh database enrolls the existing markers.
	assert.NoError(t, os.RemoveAll(filepath.Join(e.dir, "data")))
	code, stdout, _ = e.cmd(t, "doctor", "--init-root", e.master)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "enrolled master root")

	// A second master root is refused.
	other := filepath.Join(e.dir, "other")
	assert.NoError(t, os.Mkdir(other, 0o755))
	e.master = other
	e.writeConfig(t, "")
	code, _, stderr = e.cmd(t, "doctor", "--init-root", other)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "catalog already has a master root")
}

func TestShow(t *testing.T) {
	e, tracks := imported(t, albumOpts{beets: true, cover: 64})
	code, stdout, stderr := e.cmd(t, "show", `albumartist == "Artist"`)
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	for _, want := range []string{
		"Album (2000)  Artist  as-is (no MusicBrainz match)",
		" Field ", "MusicBrainz", "Pinned", "Desired", "File",
		" albumartist ", " path ", "Artist/Album (2000)/",
		" art ", "Artist/Album (2000)/cover.jpg",
		" rg_track_gain (1) ",
		" embedded (1) ", "front cover ",
	} {
		assert.Contains(t, stdout, want)
	}
	assert.NotContains(t, stdout, "*")

	// An outside edit shows only after --check rereads the file, if its
	// stat is unchanged; this edit changes the size.
	e.metaflac(t, tracks[1], "--set-tag=COMMENT=hello there")
	_, stdout, _ = e.cmd(t, "show", "--check", `any(tracks, .number == 2)`)
	assert.Contains(t, stdout, "*stripped (2)")

	code, stdout, _ = e.cmd(t, "show", `album == "nope"`)
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "no albums match")

	code, _, stderr = e.cmd(t, "show", `albumartits == "x"`)
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "query")
}

func TestStatusFresh(t *testing.T) {
	e := newEnv(t)
	code, stdout, _ := e.cmd(t, "status")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "catalog: none yet; run: turnip doctor --init-root")

	e.initRoot(t)
	_, stdout, _ = e.cmd(t, "status")
	assert.Contains(t, stdout, "config gate: not armed; run `turnip reconcile` once")
}
