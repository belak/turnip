package scan

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
)

func touch(t *testing.T, root string, paths ...string) {
	t.Helper()
	for _, p := range paths {
		full := filepath.Join(root, p)
		assert.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		assert.NoError(t, os.WriteFile(full, nil, 0o644))
	}
}

type albumSummary struct {
	Dir    string
	Tracks []string
	Other  []string
	Nested []string
}

func summarize(t *testing.T, root string, res *Result) []albumSummary {
	t.Helper()
	var out []albumSummary
	for _, a := range res.Albums {
		rel, err := filepath.Rel(root, a.Dir)
		assert.NoError(t, err)
		s := albumSummary{Dir: rel, Other: a.Other, Nested: a.Nested}
		for _, tr := range a.Tracks {
			trRel, err := filepath.Rel(a.Dir, tr)
			assert.NoError(t, err)
			s.Tracks = append(s.Tracks, trRel)
		}
		out = append(out, s)
	}
	return out
}

func TestWalk(t *testing.T) {
	root := t.TempDir()
	touch(t, root,
		"Artist/Album (2020)/01. One.flac",
		"Artist/Album (2020)/02. Two.FLAC",
		"Artist/Album (2020)/cover.jpg",
		"Artist/Album (2020)/Scans/back.jpg",
		"Artist/Album (2020)/Bonus/03. Hidden.flac",
		"Artist/Other (2021)/01. One.flac",
		"Rip/CD1/01. A.flac",
		"Rip/CD1/rip.log",
		"Rip/Disc 2/01. B.flac",
		".turnip/staging/x/01. Staged.flac",
		"Artist/.turnip/01. Also skipped.flac",
		"Empty/notes.txt",
	)

	res := Walk(root)
	assert.Equal(t, 0, len(res.Errs))
	assert.Equal(t, []albumSummary{
		{
			Dir: "Artist/Album (2020)", Tracks: []string{"01. One.flac", "02. Two.FLAC"},
			Other: []string{"cover.jpg", "Scans/back.jpg"}, Nested: []string{"Bonus"},
		},
		{Dir: "Artist/Other (2021)", Tracks: []string{"01. One.flac"}},
		// Disc directories are separate albums; no directory names are read.
		{Dir: "Rip/CD1", Tracks: []string{"01. A.flac"}, Other: []string{"rip.log"}},
		{Dir: "Rip/Disc 2", Tracks: []string{"01. B.flac"}},
	}, summarize(t, root, res))
}

func TestWalkAlbumRoot(t *testing.T) {
	root := t.TempDir()
	touch(t, root, "01. One.flac")
	res := Walk(root)
	assert.Equal(t, 1, len(res.Albums))
	assert.Equal(t, root, res.Albums[0].Dir)
}

func TestWalkSkipsSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	touch(t, outside, "Album/01. Outside.flac")
	touch(t, root, "Artist/Album (2020)/01. One.flac")
	// A link out of the root, a loop back to it, and a linked track.
	assert.NoError(t, os.Symlink(filepath.Join(outside, "Album"), filepath.Join(root, "Linked")))
	assert.NoError(t, os.Symlink(root, filepath.Join(root, "Artist/Loop")))
	assert.NoError(t, os.Symlink(filepath.Join(outside, "Album/01. Outside.flac"),
		filepath.Join(root, "Artist/Album (2020)/02. Link.flac")))

	res := Walk(root)
	assert.Equal(t, 0, len(res.Errs))
	assert.Equal(t, []albumSummary{
		{Dir: "Artist/Album (2020)", Tracks: []string{"01. One.flac"}},
	}, summarize(t, root, res))
}

func TestWalkMissing(t *testing.T) {
	res := Walk(filepath.Join(t.TempDir(), "nope"))
	assert.Equal(t, 1, len(res.Errs))
}
