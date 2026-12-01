// Package tag is the tag stage: it plans how an album's text tags and its
// turnip.toml change to match the album's effective fields, from the
// album as read, its turnip.toml, and its release. Planning is pure;
// Executor applies a plan.
package tag

import (
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
)

// How a target was chosen.
const (
	FromFlag   = "--release"
	FromLocal  = "--local"
	FromIntent = "turnip.toml"
	FromTags   = "tags"
	FromPrompt = "chosen"
)

// Target is what an album is tagged against: a release, or nothing for a
// local album.
type Target struct {
	Release string
	Local   bool
	// Source says how it was chosen.
	Source string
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
// turnip.toml, then a MUSICBRAINZ_ALBUMID every file agrees on. It reports
// false when none applies and the release has to be asked for.
func Choose(req Request, cur *intent.Intent, a *inspect.Album) (Target, bool) {
	switch {
	case req.Local:
		return Target{Local: true, Source: FromLocal}, true
	case req.Release != "":
		return Target{Release: req.Release, Source: FromFlag}, true
	case cur != nil && cur.Local():
		return Target{Local: true, Source: FromIntent}, true
	case cur != nil:
		return Target{Release: cur.Release, Source: FromIntent}, true
	}
	if id := TagRelease(a); id != "" {
		return Target{Release: id, Source: FromTags}, true
	}
	return Target{}, false
}

// TagRelease returns the MUSICBRAINZ_ALBUMID every file agrees on, or "".
func TagRelease(a *inspect.Album) string {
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
	// Disk is turnip.toml as on disk, nil when there is none. Text is the
	// text to plan from: Disk, or what the user saved in the editor.
	Disk, Text []byte
	// Fields is tags.fields.
	Fields []string
	Target Target
	// Release is the target release, nil for a local album, and Raw its
	// JSON when it was fetched rather than read from the cache.
	Release *mb.Release
	Raw     []byte
	// Refresh is set when the release was fetched as a refresh: asked for
	// with --refresh, or missing from the cache for an album that names
	// it.
	Refresh bool
	// Keep lists the fields to seed as overrides from the tags, when
	// turnip.toml is new.
	Keep []string
}

// Plan is the tag stage's work for one album.
type Plan struct {
	Dir    string
	Target Target
	// Release is the target release, nil for a local album.
	Release *mb.Release
	// Intent is the turnip.toml to write: a new one, or the text the
	// user saved in the editor. Nil leaves the file alone.
	Intent []byte
	// Proposed is the turnip.toml the editor opens: what the plan would
	// leave, written or not.
	Proposed []byte
	// CacheID and CacheRaw are the release to store in the cache.
	CacheID  string
	CacheRaw []byte
	Edits    []retag.Edit
	// Effective holds each file's effective fields, aligned with the
	// album's files, derived fields included.
	Effective []meta.Values
	// Gain and Art are the modes the planned turnip.toml sets, for the
	// other stages.
	Gain, Art intent.Mode
	// Errors stop the apply; they are on the screen too.
	Errors []string
	Screen review.Album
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
