package cli

import (
	"github.com/belak/x/versionx"

	"github.com/belak/turnip/internal/mb"
)

// contact is the project URL MusicBrainz asks clients to name in their
// User-Agent.
const contact = "https://forgejo.elwert.cloud/belak/turnip"

// musicBrainz returns a client with requests spaced at the rate limit.
func (a *app) musicBrainz() *mb.Client {
	c := &mb.Client{
		BaseURL:   mb.DefaultURL,
		UserAgent: "turnip/" + versionx.Get(Version) + " ( " + contact + " )",
		Limiter:   mb.NewLimiter(mb.Interval),
	}
	if s := a.mbService; s != nil {
		c.BaseURL, c.CoverArtURL = s.URL, s.CoverArtURL
		c.Limiter = mb.NewLimiter(s.Interval)
	}
	return c
}
