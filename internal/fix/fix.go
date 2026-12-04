// Package fix composes the tag, rename, gain, and art stages into one plan
// for one album: one screen, one approval, and one staged write per file
// carrying the text tags, the ReplayGain tags, and the pictures together.
// Load reads what the stages need after tag; Make and Compose are pure;
// Executor applies a plan.
package fix

import (
	"context"
	"slices"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/gain"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/paths"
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

// Env is what fix reads besides the album and its tag plan.
type Env struct {
	Cache    cache.Cache
	CoverArt art.CoverArt
	Paths    *paths.Renderer
	Policy   art.Policy
	// Root is the absolute, symlink-free root the album moves under.
	Root  string
	Phase Phase
	// RipChoice, for ImportCopy, is the image the rip's plan chose (see
	// art.Input).
	RipChoice *art.Image
}

// Phase is which plan of an album fix makes.
type Phase int

const (
	// Standalone fixes the album where it is.
	Standalone Phase = iota
	// ImportRip plans a rip before import copies it under the root.
	ImportRip
	// ImportCopy plans import's staged copy of the rip.
	ImportCopy
)

// Inputs are the rename, gain, and art inputs that follow a tag plan.
type Inputs struct {
	Rename rename.Input
	Gain   gain.Input
	Art    art.Input
}

// Load reads what rename, gain, and art need to plan after t. They take
// tag's planned fields, modes, and release, not the album's tags, so they
// plan for the album as tag will leave it.
func Load(ctx context.Context, env Env, a *inspect.Album, t *tag.Plan) (Inputs, error) {
	var in Inputs
	var err error
	r := rename.Input{Album: a, Values: t.Effective, Root: env.Root, Paths: env.Paths, Copy: env.Phase == ImportRip}
	if in.Rename, err = rename.Load(r); err != nil {
		return in, err
	}
	if in.Gain, err = gain.Load(env.Cache, gain.Input{Album: a, Mode: t.Gain}); err != nil {
		return in, err
	}
	ai := art.Input{Album: a, Mode: t.Art, Policy: env.Policy, Import: env.Phase != Standalone, RipChoice: env.RipChoice}
	if !t.Target.Local {
		ai.Release = t.Target.Release
	}
	if in.Art, err = art.Load(ctx, env.Cache, env.CoverArt, ai); err != nil {
		return in, err
	}
	return in, nil
}

// Make plans rename, gain, and art and composes them with t.
func Make(t *tag.Plan, in Inputs) *Plan {
	return Compose(t, rename.Make(in.Rename), gain.Make(in.Gain), art.Make(in.Art))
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

// screen is tag's screen with rename's names, rename's FILES and art's
// ART sections, and a line for ReplayGain.
func (p *Plan) screen() {
	s := p.Tag.Screen
	s.Tracks = slices.Clone(s.Tracks)
	s.Errors = p.Errors
	s.Warnings = slices.Concat(s.Warnings, p.Art.Warnings)
	s.To = p.Rename.To
	names := map[string]string{}
	for _, f := range p.Rename.Screen.Tracks {
		names[f.From] = f.To
	}
	for i := range s.Tracks {
		if to, ok := names[s.Tracks[i].From]; ok {
			s.Tracks[i].To = to
		}
	}
	s.Sections = slices.Concat(s.Sections, p.Rename.Screen.Sections)
	if len(p.Art.Lines) > 0 {
		s.Sections = append(s.Sections, review.Section{Title: review.ArtSection, Lines: p.Art.Lines})
	}
	s.Notes = slices.Concat(s.Notes, []string{p.Gain.Summary}, p.Rename.Screen.Notes)
	p.Screen = s
}
