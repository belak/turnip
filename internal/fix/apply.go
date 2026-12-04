package fix

import (
	"context"
	"errors"
	"strings"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/gain"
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
// per file, and last the renames.
func (e *Executor) Apply(ctx context.Context, p *Plan) error {
	if len(p.Errors) > 0 {
		return errors.New(strings.Join(p.Errors, "; "))
	}
	if err := tag.WriteIntent(p.Tag); err != nil {
		return err
	}
	if len(p.Gain.Measure) > 0 {
		g, err := (&gain.Executor{Cache: e.Cache, RSGain: e.RSGain}).Measure(ctx, p.Gain)
		if err != nil {
			return err
		}
		p = Compose(p.Tag, p.Rename, g, p.Art)
		if len(p.Errors) > 0 {
			return errors.New(strings.Join(p.Errors, "; "))
		}
	}
	if err := art.WriteCover(p.Art); err != nil {
		return err
	}
	if err := e.Writer.Apply(ctx, p.Tag.Dir, p.Edits); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return retag.ErrInterrupted
	}
	return rename.Apply(ctx, p.Rename)
}
