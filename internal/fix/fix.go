// Package fix composes the tag, rename, gain, and art stages into one plan
// for one album: one screen, one approval, and one staged write per file
// carrying the text tags, the ReplayGain tags, and the pictures together.
// Composing is pure; Executor applies a plan.
package fix

import (
	"slices"
	"strings"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/gain"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/rename"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tag"
)

// Plan is the four stages' plans for one album, composed.
type Plan struct {
	Tag    *tag.Plan
	Rename *rename.Plan
	Gain   *gain.Plan
	Art    *art.Plan
	// Edits merges the stages' file writes, one per file.
	Edits  []retag.Edit
	Errors []string
	Screen review.Album
}

// RenameInput is rename's input inside fix: the fields come from tag's
// plan, not the tags, so the names are the ones the files will have.
func RenameInput(a *inspect.Album, t *tag.Plan) rename.Input {
	return rename.Input{Album: a, Values: t.Effective}
}

// Names returns the names rename gives the files, for tag's Input.Names,
// or nil when the rename cannot happen.
func Names(r *rename.Plan) []string {
	if len(r.Errors) > 0 {
		return nil
	}
	return r.Names
}

// GainInput is gain's input inside fix, with tag's planned mode.
func GainInput(a *inspect.Album, t *tag.Plan) gain.Input {
	return gain.Input{Album: a, Mode: t.Gain}
}

// ArtInput is art's input inside fix, with tag's planned mode and release.
func ArtInput(a *inspect.Album, t *tag.Plan) art.Input {
	in := art.Input{Album: a, Mode: t.Art}
	if !t.Target.Local {
		in.Release = t.Target.Release
	}
	return in
}

// Compose merges the stage plans. Two stages writing the same family of
// one file is an error, though by construction they never do.
func Compose(t *tag.Plan, r *rename.Plan, g *gain.Plan, a *art.Plan) *Plan {
	p := &Plan{Tag: t, Rename: r, Gain: g, Art: a}
	p.Errors = slices.Concat(t.Errors, r.Errors, a.Errors)
	edits, err := retag.Merge(t.Edits, g.Edits, a.Edits)
	if err != nil {
		p.Errors = append(p.Errors, err.Error())
	}
	p.Edits = edits
	p.screen()
	return p
}

// Changes reports whether applying the plan does anything.
func (p *Plan) Changes() bool {
	return p.Tag.Changes() || p.Rename.Changes() || p.Gain.Changes() || p.Art.Changes()
}

func (p *Plan) screen() {
	s := p.Tag.Screen
	s.Tracks = slices.Clone(s.Tracks)
	s.Errors = p.Errors
	s.Warnings = slices.Concat(s.Warnings, p.Art.Warnings)
	s.To = p.Rename.To
	names := map[string]string{}
	for i, f := range p.Rename.Screen.Tracks {
		names[f.From] = p.Rename.Screen.Tracks[i].To
	}
	for i := range s.Tracks {
		if to, ok := names[s.Tracks[i].From]; ok {
			s.Tracks[i].To = to
		}
	}
	s.Notes = slices.Concat(s.Notes, []string{p.Art.Summary, p.Gain.Summary})
	for _, n := range p.Rename.Screen.Notes {
		if !strings.Contains(strings.Join(s.Notes, "\n"), n) {
			s.Notes = append(s.Notes, n)
		}
	}
	p.Screen = s
}
