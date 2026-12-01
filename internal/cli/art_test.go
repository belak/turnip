package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/tags"
	"github.com/belak/turnip/internal/testkit"
)

func TestArt(t *testing.T) {
	e := newEnv(t)
	srv := newMBServer(t)
	srv.cover(testkit.MBID(1), fixture.JPEG(t, 1200, 1200))
	dir := e.rip(t, "a", 2, "MUSICBRAINZ_ALBUMID", testkit.MBID(1))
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
