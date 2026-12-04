package fix

import (
	"context"
	"errors"
	"strings"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/gain"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/rename"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/tag"
)

// Executor applies fix plans. Every file write goes through Writer.
type Executor struct {
	Writer *retag.Writer
	Cache  cache.Cache
	RSGain gain.Measurer
}

// Apply writes a plan in order: turnip.toml, then ReplayGain measured
// (read-only) when the cache lacks it, the cover file, one staged write
// per file, and last the renames. It returns how many audio files it
// wrote.
func (e *Executor) Apply(ctx context.Context, p *Plan) (int, error) {
	if len(p.Errors) > 0 {
		return 0, errors.New(strings.Join(p.Errors, "; "))
	}
	if p.Tag.Intent != nil {
		e.Writer.Step("write", intent.FileName, 0)
	}
	if err := tag.WriteIntent(p.Tag); err != nil {
		return 0, err
	}
	if len(p.Gain.Measure) > 0 {
		g, err := (&gain.Executor{Cache: e.Cache, RSGain: e.RSGain, Writer: e.Writer}).Measure(ctx, p.Gain)
		if err != nil {
			return 0, err
		}
		p = Compose(p.Tag, p.Rename, g, p.Art)
		if len(p.Errors) > 0 {
			return 0, errors.New(strings.Join(p.Errors, "; "))
		}
	}
	if p.Art.Cover != nil {
		e.Writer.Step("write", p.Art.Cover.Name, 0)
	}
	if err := art.WriteCover(p.Art); err != nil {
		return 0, err
	}
	n, err := e.Writer.Apply(ctx, p.Tag.Dir, p.Edits)
	if err != nil {
		return n, err
	}
	if ctx.Err() != nil {
		return n, retag.ErrInterrupted
	}
	switch r := p.Rename; {
	case r.From != r.To:
		e.Writer.Step("move", "album", 0)
	case r.Changes():
		n := 0
		for _, m := range r.Moves {
			if !strings.HasPrefix(m.To, rename.AsidePrefix) {
				n++
			}
		}
		e.Writer.Step("rename", retag.Files(n), 0)
	}
	return n, rename.Apply(ctx, p.Rename)
}
