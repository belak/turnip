package tag

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/retag"
)

// Executor applies tag plans.
type Executor struct {
	Writer  *retag.Writer
	Cache   cache.Cache
	Backups intent.Backups
	// Now stamps backups.
	Now func() time.Time
	// Backup is the path of the last backup made, if any.
	Backup string
}

// Apply writes a plan in order: turnip.toml (backed up first when asked),
// then the release cache entry, then the tags.
func (e *Executor) Apply(ctx context.Context, p *Plan) error {
	if len(p.Errors) > 0 {
		return errors.New(strings.Join(p.Errors, "; "))
	}
	if err := e.WriteIntent(p); err != nil {
		return err
	}
	if err := e.WriteCache(p); err != nil {
		return err
	}
	return e.Writer.Apply(ctx, p.Dir, p.Edits)
}

// WriteIntent backs up and writes the plan's turnip.toml, if it has one.
func (e *Executor) WriteIntent(p *Plan) error {
	if p.Intent == nil {
		return nil
	}
	if p.Backup {
		path, err := e.Backups.Save(p.Dir, p.Old, e.Now())
		if err != nil {
			return err
		}
		e.Backup = path
	}
	return intent.Write(p.Dir, p.Intent)
}

// WriteCache stores the plan's release, if it fetched one.
func (e *Executor) WriteCache(p *Plan) error {
	if p.CacheRaw == nil {
		return nil
	}
	return e.Cache.PutRelease(p.CacheID, p.CacheRaw)
}
