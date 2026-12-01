package fix

import (
	"context"
	"errors"
	"strings"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/gain"
	"github.com/belak/turnip/internal/rename"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/tag"
)

// Executor applies fix plans through the stages' executors.
type Executor struct {
	Tag    *tag.Executor
	Gain   *gain.Executor
	Writer *retag.Writer
}

// Apply writes a plan in order: turnip.toml and the release cache entry,
// then ReplayGain measured (read-only) when the cache lacks it, the cover
// file, one staged write per file, and last the renames. gin is the gain
// input the plan was made from.
func (e *Executor) Apply(ctx context.Context, p *Plan, gin gain.Input) (*Plan, error) {
	if len(p.Errors) > 0 {
		return p, errors.New(strings.Join(p.Errors, "; "))
	}
	if err := e.Tag.WriteIntent(p.Tag); err != nil {
		return p, err
	}
	if err := e.Tag.WriteCache(p.Tag); err != nil {
		return p, err
	}
	if len(p.Gain.Measure) > 0 {
		gin, err := e.Gain.Measure(ctx, gin, p.Gain)
		if err != nil {
			return p, err
		}
		p = Compose(p.Tag, p.Rename, gain.Make(gin), p.Art)
		if len(p.Errors) > 0 {
			return p, errors.New(strings.Join(p.Errors, "; "))
		}
	}
	if err := art.WriteCover(p.Art); err != nil {
		return p, err
	}
	if err := e.Writer.Apply(ctx, p.Tag.Dir, p.Edits); err != nil {
		return p, err
	}
	if ctx.Err() != nil {
		return p, retag.ErrInterrupted
	}
	return p, rename.Apply(ctx, p.Rename)
}
