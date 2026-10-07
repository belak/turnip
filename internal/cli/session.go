package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/lock"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/roots"
)

// session is an opened config and catalog for one command.
type session struct {
	cfg     *config.Config
	cfgPath string
	db      *db.DB
	master  fsafe.Root
	policy  catalog.Policy
	lock    *lock.Lock
}

func (s *session) Close() {
	if s.db != nil {
		s.db.Close()
	}
	if s.lock != nil {
		_ = s.lock.Release()
	}
}

// writerOpts says which gates a writing command checks.
type writerOpts struct {
	// configGate refuses to run while the master-policy hash differs from
	// the one last reconciled. Only reconcile skips it.
	configGate bool
	// writesMaster needs the master-writing helpers on PATH.
	writesMaster bool
}

// openWriter checks the gates in spec order (config validity, config gate,
// roots, helpers, single writer) and opens the catalog for writing. It also
// clears the master root's staging directory.
func (a *app) openWriter(ctx context.Context, opts writerOpts) (*session, error) {
	s, err := a.openConfig()
	if err != nil {
		return nil, err
	}
	dbPath, err := config.DefaultDatabasePath()
	if err != nil {
		return nil, failureErr(err)
	}
	l, err := lock.Acquire(lock.Path(dbPath))
	if err != nil {
		return nil, failureErr(err)
	}
	s.lock = l
	if s.db, err = db.Open(ctx, dbPath); err != nil {
		s.Close()
		return nil, failureErr(err)
	}

	if opts.configGate {
		if err := s.checkConfigGate(ctx); err != nil {
			s.Close()
			return nil, usageErr(err)
		}
	}
	if err := roots.Check(ctx, s.db.Q, config.MasterKind, s.master.Path); err != nil {
		s.Close()
		return nil, usageErr(err)
	}
	var helpers []string
	if opts.writesMaster {
		helpers = s.helpersFor()
	}
	for _, h := range helpers {
		if _, err := exec.LookPath(h); err != nil {
			s.Close()
			return nil, usageErr(fmt.Errorf("%s is needed and not on PATH; see turnip doctor", h))
		}
	}
	if err := s.master.ClearStaging(); err != nil {
		s.Close()
		return nil, failureErr(err)
	}
	return s, nil
}

// openReader opens the config and, if it exists, the catalog, without the
// writer lock. A missing catalog leaves db nil. The config gate only warns.
func (a *app) openReader(ctx context.Context) (*session, error) {
	s, err := a.openConfig()
	if err != nil {
		return nil, err
	}
	dbPath, err := config.DefaultDatabasePath()
	if err != nil {
		return nil, failureErr(err)
	}
	s.db, err = db.OpenExisting(ctx, dbPath)
	if errors.Is(err, db.ErrNotFound) {
		return s, nil
	}
	if err != nil {
		return nil, failureErr(err)
	}
	if err := s.checkConfigGate(ctx); err != nil {
		a.warn("%v", err)
	}
	return s, nil
}

func (a *app) openConfig() (*session, error) {
	cfg, path, err := a.loadConfig(true)
	if err != nil {
		return nil, err
	}
	r, err := paths.New(cfg.Paths)
	if err != nil {
		return nil, usageErr(err)
	}
	master, err := fsafe.NewRoot(cfg.Library.Master)
	if err != nil {
		return nil, usageErr(err)
	}
	return &session{
		cfg:     cfg,
		cfgPath: path,
		master:  master,
		policy: catalog.Policy{
			Renderer: r, Art: art.FromConfig(cfg.Art), ReplayGain: cfg.Analysis.ReplayGain,
			Featured: meta.Featured{Move: cfg.Policy.FeaturedArtists, Format: cfg.Policy.FeaturedInTitle},
		},
	}, nil
}

// gateState is the config gate's state.
type gateState uint8

const (
	gateNotArmed gateState = iota
	gateClear
	gateBlocked
)

func (s *session) gate(ctx context.Context) (gateState, error) {
	stored, ok, err := db.Setting(ctx, s.db.Q, db.SettingPolicyHash)
	switch {
	case err != nil:
		return 0, err
	case !ok:
		return gateNotArmed, nil
	case stored != catalog.PolicyHash(s.cfg):
		return gateBlocked, nil
	default:
		return gateClear, nil
	}
}

func (s *session) checkConfigGate(ctx context.Context) error {
	state, err := s.gate(ctx)
	if err != nil {
		return err
	}
	if state == gateBlocked {
		return errors.New("the master policy in the config changed since the master was last reconciled; run: turnip reconcile")
	}
	return nil
}

// helpersFor lists the helpers a master-writing command needs.
func (s *session) helpersFor() []string {
	h := []string{"flac"}
	if s.cfg.Analysis.ReplayGain {
		h = append(h, "rsgain")
	}
	return h
}
