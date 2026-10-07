package meta

import "github.com/belak/turnip/internal/mb"

// Featured is the featured-artist house policy.
type Featured struct {
	// Move moves a featured credit from the artist into the title.
	Move bool
	// Format is the title suffix, with {} for the featured artists.
	Format string
}

// FromRelease builds an album from its accepted MusicBrainz release.
// Each file maps to a release track by releaseTracks[i], its
// release-track ID; a file with none, or with an ID the release does not
// have, is an unmatched local track built from its import snapshot. Genre
// and lyrics always come from the import snapshot. Tracks keep the input
// order.
func FromRelease(r *mb.Release, files []TrackTags, releaseTracks []string, feat Featured) *Album {
	a := &Album{
		Album:            r.Title,
		Genre:            Genre(files),
		Date:             r.Date,
		OriginalDate:     r.ReleaseGroup.FirstReleaseDate,
		Compilation:      mb.IsVariousArtists(r.ArtistCredit),
		MBAlbumID:        r.ID,
		MBReleaseGroupID: r.ReleaseGroup.ID,
		Media:            len(r.Media),
	}
	a.AlbumArtist, a.AlbumArtistSort, a.MBAlbumArtistID = mb.Flatten(r.ArtistCredit)

	byID := map[string]mb.TrackRef{}
	for _, t := range r.Tracks() {
		byID[t.Track.ID] = t
	}
	for i, f := range files {
		ref, ok := byID[releaseTracks[i]]
		if releaseTracks[i] == "" || !ok {
			a.Tracks = append(a.Tracks, TrackFromTags(f))
			continue
		}
		mt := ref.Track
		credit := mt.ArtistCredit
		if len(credit) == 0 {
			credit = r.ArtistCredit
		}
		t := &Track{
			Title:            mt.Title,
			Disc:             ref.Disc,
			Number:           mt.Position,
			Lyrics:           first(f.Tags, byName["lyrics"].Tags),
			MBTrackID:        mt.Recording.ID,
			MBReleaseTrackID: mt.ID,
		}
		t.Artist, _, t.MBArtistID = mb.Flatten(credit)
		t.Composer, t.ComposerSort = mt.Recording.Composers()
		if feat.Move {
			t.Artist, t.Title = MoveFeatured(t.Artist, a.AlbumArtist, t.Title, feat.Format)
		}
		a.Tracks = append(a.Tracks, t)
	}
	a.Derive()
	return a
}
