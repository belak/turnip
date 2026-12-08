// Package tag is the tag stage: it plans how an album's text tags and its
// turnip.toml change to match the album's effective fields, from the
// album as read, its turnip.toml, and its release. Planning is pure;
// Executor applies a plan.
package tag

import (
	"time"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
)

// Source is how a target was chosen, as the screen names it.
type Source string

// Sources.
const (
	FromFlag   Source = "--release"
	FromLocal  Source = "--local"
	FromIntent Source = "turnip.toml"
	FromTags   Source = "tags"
	FromPrompt Source = "chosen"
)

// Target is what an album is tagged against: a release, or nothing for a
// local album.
type Target struct {
	Release string
	Local   bool
}

// Request is what the command asked for.
type Request struct {
	// Release is --release as an ID; Local is --local.
	Release string
	Local   bool
	// Keep lists the fields --keep seeds as overrides from the tags.
	Keep []string
}

// Choose finds the target in order: --local or --release, then
// turnip.toml, then a MUSICBRAINZ_ALBUMID every file agrees on. It also
// returns how it was found, for the screen. It reports false when none
// applies and the release has to be asked for.
func Choose(req Request, cur *intent.Intent, a *inspect.Album) (t Target, from Source, ok bool) {
	switch {
	case req.Local:
		return Target{Local: true}, FromLocal, true
	case req.Release != "":
		return Target{Release: req.Release}, FromFlag, true
	case cur != nil && cur.Local():
		return Target{Local: true}, FromIntent, true
	case cur != nil:
		return Target{Release: cur.Release}, FromIntent, true
	}
	if id := ReleaseInTags(a); id != "" {
		return Target{Release: id}, FromTags, true
	}
	return Target{}, "", false
}

// ReleaseInTags returns the MUSICBRAINZ_ALBUMID every file agrees on, or "".
func ReleaseInTags(a *inspect.Album) string {
	id := ""
	for i, f := range a.Files {
		v := f.Values.Get("mb_albumid")
		if v == "" || (i > 0 && v != id) || !mb.IsMBID(v) {
			return ""
		}
		id = v
	}
	return id
}

// Input is everything a tag plan depends on.
type Input struct {
	Album *inspect.Album
	// Disk is turnip.toml as on disk, nil when there is none. Cur is the
	// turnip.toml to plan from: Disk, or what the user saved in the
	// editor.
	Disk, Cur *intent.Intent
	// Fields is tags.fields.
	Fields []string
	Target Target
	// From says how the target was chosen. It is ignored, and
	// turnip.toml is the source, when the album already has one.
	From Source
	// Release is the target release, nil for a local album, and Fetched
	// is set when it came from MusicBrainz rather than the cache.
	Release *mb.Release
	Fetched bool
	// Refresh is set when --refresh asked for the release again.
	Refresh bool
	// FeaturedArtists is tags.featured_artists: where a track's featured
	// artists go. turnip.toml's featured_artists overrides it.
	FeaturedArtists string
	// Tolerance is how far a file's duration may be from its release
	// track's before the screen flags it. turnip.toml's duration_tolerance
	// overrides it.
	Tolerance time.Duration
	// Keep lists the fields to seed as overrides from the tags, when
	// turnip.toml is new.
	Keep []string
	// Paths renders the paths.album template, for labelling each table
	// with its file's name after fix. Nil labels them by number and
	// title.
	Paths *paths.Renderer
}

// featured is where featured artists go for this album: turnip.toml's
// setting, else the config's.
func (in Input) featured() string {
	if in.Cur != nil && in.Cur.FeaturedArtists != "" {
		return in.Cur.FeaturedArtists
	}
	return in.FeaturedArtists
}

// tolerance is the duration tolerance for this album: turnip.toml's
// setting, else the config's.
func (in Input) tolerance() time.Duration {
	if in.Cur != nil && in.Cur.Tolerance != nil {
		return *in.Cur.Tolerance
	}
	return in.Tolerance
}

// Plan is the tag stage's work for one album.
type Plan struct {
	Dir    string
	Target Target
	// From says how the target was chosen. It is ignored, and
	// turnip.toml is the source, when the album already has one.
	From Source
	// Release is the target release, nil for a local album.
	Release *mb.Release
	// Intent is the turnip.toml to write: a new one (Created), or the
	// text the user saved in the editor. Nil leaves the file alone.
	Intent  []byte
	Created bool
	// Proposed is the turnip.toml the editor opens and tag --write-toml
	// writes: the file on disk or saved, with a table added at its end
	// for each file that has none, else the one turnip would create,
	// written or not.
	Proposed []byte
	// Hints are what the editor shows under each table of Proposed: what
	// each field resolves to now (intent.WithHints).
	Hints []intent.RefTable
	// Current is the file on disk or saved, without those tables: a save
	// from the editor that leaves it as it is changes nothing. Nil when
	// turnip would create the file.
	Current []byte
	Edits   []retag.Edit
	// Effective holds each file's effective fields, aligned with the
	// album's files, derived fields included.
	Effective []meta.Values
	// Gain and Art are the modes the planned turnip.toml sets, and Paths
	// its path overrides for each file (intent.PathLayers), for the other
	// stages.
	Gain, Art intent.Mode
	Paths     []meta.Layer
	// Errors stop the apply; they are on the screen too.
	Errors []string
	Screen review.Album
}

// IntentSteps is the step that writes turnip.toml, if the plan writes it.
func (p *Plan) IntentSteps() []review.Step {
	switch {
	case p.Intent == nil:
		return nil
	case p.Created:
		return []review.Step{{Phase: "write", Action: intent.FileName + " (new)"}}
	default:
		return []review.Step{{Phase: "write", Action: intent.FileName + " (as edited)"}}
	}
}

// Changes reports whether applying the plan writes anything to the album.
func (p *Plan) Changes() bool {
	if p.Intent != nil {
		return true
	}
	for _, e := range p.Edits {
		if !e.Change.Empty() {
			return true
		}
	}
	return false
}
