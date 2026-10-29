// Package inspect reads an album directory's files and their tags,
// without the library database.
package inspect

import (
	"cmp"
	"slices"

	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/scan"
	"github.com/belak/turnip/internal/tags"
)

// Album is an album directory as read from disk.
type Album struct {
	Dir string
	// Files holds each audio file, sorted by disc, number, then path.
	Files []*tags.File
	// Values holds the stored fields each file's tags give, aligned with
	// Files.
	Values []meta.Values
	// Other lists non-audio files, relative to Dir.
	Other []string
	// Errs are files that could not be read. They are left out of Files.
	Errs []error
}

// Read reads every audio file of a scanned album.
func Read(sa scan.Album) *Album {
	a := &Album{Dir: sa.Dir, Other: sa.Other}
	for _, tr := range sa.Tracks {
		f, err := tags.Read(tr.Path)
		if err != nil {
			a.Errs = append(a.Errs, err)
			continue
		}
		a.Files = append(a.Files, f)
		a.Values = append(a.Values, meta.FromTags(f.Tags))
	}

	order := make([]int, len(a.Files))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(x, y int) int {
		vx, vy := a.Values[x], a.Values[y]
		return cmp.Or(
			cmp.Compare(vx.Int("disc"), vy.Int("disc")),
			cmp.Compare(vx.Int("number"), vy.Int("number")),
			cmp.Compare(a.Files[x].Path, a.Files[y].Path),
		)
	})
	files := make([]*tags.File, len(order))
	values := make([]meta.Values, len(order))
	for i, j := range order {
		files[i], values[i] = a.Files[j], a.Values[j]
	}
	a.Files, a.Values = files, values
	return a
}
