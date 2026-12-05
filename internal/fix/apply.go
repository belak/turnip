package fix

import (
	"context"
	"errors"
	"strings"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/compress"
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
	// Jobs is how many files compress encodes at once; 0 is one per CPU.
	Jobs int
}

// Apply writes a plan in order: turnip.toml, then ReplayGain measured
// (read-only) when the cache lacks it, the cover file, one staged write
// per file, compression, and last the renames. It returns how many audio
// files it wrote, compression aside.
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
		p = Compose(p.Tag, p.Rename, g, p.Art, p.Compress)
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
	if p.Compress.Changes() {
		// The writes changed the files' stat; flac keeps the tags they
		// wrote.
		if err := p.Compress.Restat(); err != nil {
			return n, err
		}
		ce := &compress.Executor{FLAC: e.Writer.FLAC, Cache: e.Cache, Progress: e.Writer.Progress, Jobs: e.Jobs}
		if _, err := ce.Apply(ctx, p.Compress); err != nil {
			return n, err
		}
	}
	return n, rename.Executor{Progress: e.Writer}.Apply(ctx, p.Rename)
}
