package tag

import (
	"context"
	"errors"
	"strings"

	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/retag"
)

// Executor applies tag plans.
type Executor struct {
	Writer *retag.Writer
}

// Apply writes a plan in order: turnip.toml, then the tags.
func (e *Executor) Apply(ctx context.Context, p *Plan) error {
	if len(p.Errors) > 0 {
		return errors.New(strings.Join(p.Errors, "; "))
	}
	if err := e.WriteIntent(p); err != nil {
		return err
	}
	return e.Writer.Apply(ctx, p.Dir, p.Edits)
}

// WriteIntent writes the plan's turnip.toml, if it has one.
func (e *Executor) WriteIntent(p *Plan) error {
	if p.Intent == nil {
		return nil
	}
	return intent.Write(p.Dir, p.Intent)
}
