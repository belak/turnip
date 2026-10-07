// Package inspect reads an album directory's files into desired metadata,
// without a catalog.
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
	// Meta is the desired metadata, with the files' tags as its import
	// snapshot. Tracks are sorted by disc and number.
	Meta *meta.Album
	// Files holds each track's file, aligned with Meta.Tracks.
	Files []*tags.File
	// Discs holds each file's disc number from a CD1/CD2-style directory,
	// or 0, aligned with Files.
	Discs []int
	// Other lists non-audio files, relative to Dir.
	Other []string
	// Errs are files that could not be read. They are left out of Meta.
	Errs []error
}

// Read reads every audio file of a scanned album.
func Read(sa scan.Album) *Album {
	a := &Album{Dir: sa.Dir, Other: sa.Other}

	var snaps []meta.TrackTags
	for _, tr := range sa.Tracks {
		f, err := tags.Read(tr.Path)
		if err != nil {
			a.Errs = append(a.Errs, err)
			continue
		}
		snap := f.Snapshot()
		snap.Disc = tr.Disc
		snaps = append(snaps, snap)
		a.Files = append(a.Files, f)
		a.Discs = append(a.Discs, tr.Disc)
	}

	a.Meta = meta.FromTags(snaps)

	// Sort tracks and files together, by disc, number, then path.
	order := make([]int, len(a.Files))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(x, y int) int {
		tx, ty := a.Meta.Tracks[x], a.Meta.Tracks[y]
		return cmp.Or(
			cmp.Compare(tx.Disc, ty.Disc),
			cmp.Compare(tx.Number, ty.Number),
			cmp.Compare(a.Files[x].Path, a.Files[y].Path),
		)
	})
	tracks := make([]*meta.Track, len(order))
	files := make([]*tags.File, len(order))
	discs := make([]int, len(order))
	for i, j := range order {
		tracks[i], files[i], discs[i] = a.Meta.Tracks[j], a.Files[j], a.Discs[j]
	}
	a.Meta.Tracks, a.Files, a.Discs = tracks, files, discs
	return a
}
