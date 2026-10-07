package cli

import (
	"time"

	"github.com/belak/x/versionx"

	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/match"
	"github.com/belak/turnip/internal/mb"
)

// contact is the project URL MusicBrainz asks clients to name in their
// User-Agent.
const contact = "https://forgejo.elwert.cloud/belak/turnip"

// musicBrainz returns a client for the session: requests spaced at the
// rate limit, responses cached in the catalog database for cache_hours.
// noCache refetches every request, still caching the responses.
func (a *app) musicBrainz(s *session, noCache bool) *mb.Client {
	c := &mb.Client{
		BaseURL:   mb.DefaultURL,
		UserAgent: "turnip/" + versionx.Get(Version) + " ( " + contact + " )",
		Limiter:   mb.NewLimiter(mb.Interval),
		Cache:     db.MBCache{Q: s.db.Q},
		MaxAge:    time.Duration(s.cfg.MB.CacheHours) * time.Hour,
		NoCache:   noCache,
	}
	if a.mbService != nil {
		c.BaseURL = a.mbService.URL
		c.Limiter = mb.NewLimiter(a.mbService.Interval)
	}
	return c
}

func (s *session) prefs() match.Prefs {
	return match.Prefs{Media: s.cfg.Match.Media, Countries: s.cfg.Match.Countries}
}
