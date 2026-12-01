package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/tags"
)

func TestArt(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.cover(mbid(1), fixture.JPEG(t, 1200, 1200))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", mbid(1))
	fixture.WriteJPEG(t, filepath.Join(dir, "folder.jpg"), 600, 600)

	code, out, stderr := e.cmd(t, "art", "-n", dir)
	assert.Equal(t, exitPending, code, stderr)
	assert.Contains(t, out, "cover.jpg from the Cover Art Archive, 1200×1200 JPEG, will be written")
	_, err := os.Stat(filepath.Join(dir, "cover.jpg"))
	assert.True(t, os.IsNotExist(err))

	code, out, stderr = e.answer(t, "a\n", "art", dir)
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "cover.jpg written")
	data, err := os.ReadFile(filepath.Join(dir, "cover.jpg"))
	assert.NoError(t, err)
	info, err := art.Inspect(data)
	assert.NoError(t, err)
	assert.Equal(t, 1200, info.Width)
	f, err := tags.Read(filepath.Join(dir, "01 song1.flac"))
	assert.NoError(t, err)
	assert.Equal(t, 1, len(f.Images))
	assert.Equal(t, 1024, f.Images[0].Width)

	hits := len(srv.requests())
	code, out, _ = e.cmd(t, "art", dir)
	assert.Equal(t, exitOK, code)
	assert.Equal(t, dir+": up to date\n", out)
	assert.Equal(t, hits, len(srv.requests()), "a cover file needs no network")

	// A cover dropped in is picked up.
	fixture.WriteFile(t, filepath.Join(dir, "cover.jpg"), fixture.JPEG(t, 400, 400))
	code, out, _ = e.cmd(t, "art", "-n", dir)
	assert.Equal(t, exitPending, code)
	assert.Contains(t, out, "keep cover.jpg, 400×400 JPEG")

	// Two cover files are an error.
	fixture.WriteFile(t, filepath.Join(dir, "cover.png"), fixture.PNG(t, 10, 10))
	code, out, _ = e.cmd(t, "art", "-n", dir)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, out, "error: cover.jpg and cover.png both exist; delete one")
}

func TestArtTrackMode(t *testing.T) {
	e := newEnv(t)
	dir := e.rip(t, "a", 1)
	fixture.WriteJPEG(t, filepath.Join(dir, "cover.jpg"), 100, 100)
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "turnip.toml"), []byte("mb_release = \"\"\nart = \"track\"\n"), 0o644))
	code, out, _ := e.cmd(t, "art", dir)
	assert.Equal(t, exitOK, code, out)
	assert.Equal(t, dir+": up to date\n", out)
}
