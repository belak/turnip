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
	// Was is the release the values in Text were written against, ""
	// for a local album, and HasWas says there is one: false only before
	// the album has a turnip.toml. Disk's mb_release normally; after an
	// edit, the release the edited text was proposed for, so editing
	// mb_release is a rematch as --release is.
	Was    string
	HasWas bool
	// Prior is release Was when the target is another one, needed to go
	// local and to show the old release.
	Prior *mb.Release
	Keep  []string
	// Names, when set, are the names the files will have once renamed
	// (aligned with the album's files), as inside fix: a rewritten
	// turnip.toml names them after its table headings and in the keys of
	// files that share audio.
	Names []string
}

// Plan is the tag stage's work for one album.
type Plan struct {
	Dir    string
	Target Target
	// Release is the target release, nil for a local album.
	Release *mb.Release
	// Intent is the turnip.toml to write, or nil to leave it. Old is the
	// file it replaces, and Backup says to copy Old aside first.
	Intent []byte
	Old    []byte
	Backup bool
	// Proposed is the turnip.toml the editor opens: Intent, or the text
	// planned from.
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
