package tag

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/retag"
)

// Releases gets a release from the cache, or from MusicBrainz when it is
// not cached or refresh is set.
type Releases interface {
	Get(ctx context.Context, id string, refresh bool) (*cache.Release, error)
}

// Load reads the release in.Target names into in.Release, fetching it
// again when in.Refresh is set, and sets in.Fetched when it came from
// MusicBrainz. A local album has no release.
func Load(ctx context.Context, rs Releases, in Input) (Input, error) {
	in.Release, in.Fetched = nil, false
	if in.Target.Local {
		return in, nil
	}
	r, err := rs.Get(ctx, in.Target.Release, in.Refresh)
	if errors.Is(err, mb.ErrNotFound) {
		return in, fmt.Errorf("release %s: %w", in.Target.Release, err)
	}
	if err != nil {
		return in, err
	}
	in.Release, in.Fetched = r.Release, r.Fetched
	return in, nil
}

// Executor applies tag plans.
type Executor struct {
	Writer *retag.Writer
}

// Apply writes a plan in order: turnip.toml, then the tags. It returns
// how many audio files it wrote.
func (e *Executor) Apply(ctx context.Context, p *Plan) (int, error) {
	if len(p.Errors) > 0 {
		return 0, errors.New(strings.Join(p.Errors, "; "))
	}
	if p.Intent != nil {
		e.Writer.Step("write", intent.FileName, 0)
	}
	if err := WriteIntent(p); err != nil {
		return 0, err
	}
	return e.Writer.Apply(ctx, p.Dir, p.Edits)
}

// WriteIntent writes the plan's turnip.toml, if it has one.
func WriteIntent(p *Plan) error {
	if p.Intent == nil {
		return nil
	}
	return intent.Write(p.Dir, p.Intent)
}
