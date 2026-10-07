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
	Discs  []int
	Other  []string
}

func summarize(t *testing.T, root string, res *Result) []albumSummary {
	t.Helper()
	var out []albumSummary
	for _, a := range res.Albums {
		rel, err := filepath.Rel(root, a.Dir)
		assert.NoError(t, err)
		s := albumSummary{Dir: rel, Other: a.Other}
		for _, tr := range a.Tracks {
			trRel, err := filepath.Rel(a.Dir, tr.Path)
			assert.NoError(t, err)
			s.Tracks = append(s.Tracks, trRel)
			s.Discs = append(s.Discs, tr.Disc)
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
		"Artist/Album (2020)/Scans/03. Hidden.flac",
		"Artist/Other (2021)/01. One.flac",
		"Rip/CD1/01. A.flac",
		"Rip/CD1/rip.log",
		"Rip/Disc 2/01. B.flac",
		"Mixed/CD1/01. A.flac",
		"Mixed/Scans/back.jpg",
		".turnip/staging/x/01. Staged.flac",
		"Artist/.turnip/01. Also skipped.flac",
		"Empty/notes.txt",
	)

	res := Walk(root)
	assert.Equal(t, 0, len(res.Errs))
	assert.Equal(t, []albumSummary{
		{Dir: "Artist/Album (2020)", Tracks: []string{"01. One.flac", "02. Two.FLAC"}, Discs: []int{0, 0}, Other: []string{"cover.jpg"}},
		{Dir: "Artist/Other (2021)", Tracks: []string{"01. One.flac"}, Discs: []int{0}},
		{Dir: "Mixed/CD1", Tracks: []string{"01. A.flac"}, Discs: []int{0}},
		{Dir: "Rip", Tracks: []string{"CD1/01. A.flac", "Disc 2/01. B.flac"}, Discs: []int{1, 2}, Other: []string{"CD1/rip.log"}},
	}, summarize(t, root, res))
	assert.Equal(t, []string{filepath.Join(root, "Artist/Album (2020)/Scans")}, res.Nested)
}

func TestWalkAlbumRoot(t *testing.T) {
	root := t.TempDir()
	touch(t, root, "01. One.flac")
	res := Walk(root)
	assert.Equal(t, 1, len(res.Albums))
	assert.Equal(t, root, res.Albums[0].Dir)
}

func TestWalkMissing(t *testing.T) {
	res := Walk(filepath.Join(t.TempDir(), "nope"))
	assert.Equal(t, 1, len(res.Errs))
}
