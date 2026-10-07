package importer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/match"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
)

// File dispositions.
const (
	// Mapped files take their metadata from their release track.
	Mapped = "mapped"
	// LocalTrack files are imported as unmatched tracks from their own
	// tags.
	LocalTrack = "local"
	// SkipFile files are not imported: left in place, or not copied.
	SkipFile = "skip"
)

// How a release was found.
const (
	SourceExplicit = "release ID given"
	SourceTags     = "release ID in tags"
	SourceSearch   = "search"
	SourceChosen   = "chosen in review"
)

// maxLookups bounds how many search results are looked up to compare
// durations.
const maxLookups = 10

// Choice is the current proposal for an album: the release (nil for
// as-is), each file's disposition and release track, and pins chosen in
// review. Changing it changes the proposal, never the files.
type Choice struct {
	Release *mb.Release
	Resp    mb.Response
	Source  string
	Map     match.Mapping
	// Disp holds each file's disposition; "" is undecided.
	Disp []string
	// Pins are chosen in review (keep file value, Edit). Track pins use
	// the candidate's track IDs, -1-i for file i.
	Pins []dbq.Pin
	// Unpinned holds pins an Edit removed, so a filename hint does not
	// come back.
	Unpinned map[string]bool
	// Decided holds the file → MB differences already answered.
	Decided map[string]bool
}

// TrackID is the candidate track ID of file i.
func TrackID(i int) int64 { return int64(-1 - i) }

func fileIndex(id int64) int { return int(-1 - id) }

func pinKey(trackID sql.NullInt64, field string) string {
	if !trackID.Valid {
		return "album " + field
	}
	return strconv.FormatInt(trackID.Int64, 10) + " " + field
}

// Matched reports whether the choice links a release.
func (ch *Choice) Matched() bool { return ch != nil && ch.Release != nil }

// asIs returns an unmatched choice: every file a local track.
func asIs(n int) *Choice {
	ch := &Choice{Disp: make([]string, n), Map: match.Mapping{Tracks: make([]string, n), By: make([]string, n)}}
	for i := range ch.Disp {
		ch.Disp[i] = LocalTrack
	}
	return ch
}

// withRelease returns a choice for a release with files mapped
// automatically; unmapped files are undecided.
func withRelease(r *mb.Release, resp mb.Response, source string, locals []match.Local) *Choice {
	ch := &Choice{Release: r, Resp: resp, Source: source, Map: match.Map(r, locals), Disp: make([]string, len(locals))}
	for i, id := range ch.Map.Tracks {
		if id != "" {
			ch.Disp[i] = Mapped
		}
	}
	return ch
}

// Undecided lists files whose disposition needs a decision.
func (c *Candidate) Undecided() []int {
	var out []int
	for i, d := range c.Choice.Disp {
		if d == "" {
			out = append(out, i)
		}
	}
	return out
}

// TagReleaseIDs returns the distinct MUSICBRAINZ_ALBUMID values in the
// files, in order.
func (c *Candidate) TagReleaseIDs() []string {
	f, _ := meta.Lookup("mb_albumid")
	var out []string
	for _, l := range c.Locals {
		for _, v := range meta.TagValues(l.Tags, f.Tags) {
			if v != "" && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	return out
}

// Match finds the album's initial proposal, in the spec's order: an
// explicit release ID, the release ID in the files' tags, then (for a
// copying import) a ranked search. Conflicting tag IDs are ambiguous:
// each becomes a candidate and the proposal stays as-is. An in-place
// import without an ID is proposed as-is. Lookup failures are notes.
func (im *Importer) Match(ctx context.Context, c *Candidate, explicit string, search bool) {
	c.Choice = asIs(len(c.Locals))
	if len(c.Locals) == 0 {
		return
	}
	if explicit != "" {
		im.chooseByID(ctx, c, explicit, SourceExplicit)
		return
	}
	ids := c.TagReleaseIDs()
	switch {
	case len(ids) == 1:
		im.chooseByID(ctx, c, ids[0], SourceTags)
		return
	case len(ids) > 1:
		c.Ambiguous = ids
		for _, id := range ids {
			r, _, err := im.MB.Release(ctx, id, 0)
			if err != nil {
				c.MatchNotes = append(c.MatchNotes, fmt.Sprintf("release %s from tags: %v", id, err))
				continue
			}
			mc := &match.Candidate{Release: r, Full: r, Source: SourceTags}
			mc.Score(c.Locals, im.Prefs)
			c.Candidates = append(c.Candidates, mc)
		}
		return
	}
	if !search {
		return
	}
	if err := im.Search(ctx, c); err != nil {
		c.MatchNotes = append(c.MatchNotes, "search: "+err.Error())
		return
	}
	if len(c.Candidates) > 0 {
		top := c.Candidates[0]
		if err := im.choose(ctx, c, top, SourceSearch); err != nil {
			c.MatchNotes = append(c.MatchNotes, err.Error())
		}
	}
}

// chooseByID looks up a release and makes it the proposal. It also
// becomes the first candidate.
func (im *Importer) chooseByID(ctx context.Context, c *Candidate, id, source string) {
	r, resp, err := im.MB.Release(ctx, id, 0)
	if err != nil {
		c.MatchNotes = append(c.MatchNotes, fmt.Sprintf("release %s (%s): %v", id, source, err))
		return
	}
	mc := &match.Candidate{Release: r, Full: r, Source: source}
	mc.Score(c.Locals, im.Prefs)
	c.Candidates = append([]*match.Candidate{mc}, slices.DeleteFunc(c.Candidates, func(o *match.Candidate) bool {
		return o.Release.ID == r.ID
	})...)
	c.Choice = withRelease(r, resp, source, c.Locals)
}

// ChooseID makes a release, given by ID in review, the proposal.
func (im *Importer) ChooseID(ctx context.Context, c *Candidate, id string) error {
	r, resp, err := im.MB.Release(ctx, id, 0)
	if err != nil {
		return err
	}
	c.Choice = withRelease(r, resp, SourceChosen, c.Locals)
	if !slices.ContainsFunc(c.Candidates, func(o *match.Candidate) bool { return o.Release.ID == r.ID }) {
		mc := &match.Candidate{Release: r, Full: r, Source: SourceChosen}
		mc.Score(c.Locals, im.Prefs)
		c.Candidates = append(c.Candidates, mc)
	}
	return nil
}

// Choose makes candidate n the proposal.
func (im *Importer) Choose(ctx context.Context, c *Candidate, n int) error {
	if n < 0 || n >= len(c.Candidates) {
		return errors.New("no such candidate")
	}
	return im.choose(ctx, c, c.Candidates[n], SourceChosen)
}

func (im *Importer) choose(ctx context.Context, c *Candidate, mc *match.Candidate, source string) error {
	r, resp, err := im.MB.Release(ctx, mc.Release.ID, 0)
	if err != nil {
		return fmt.Errorf("release %s: %w", mc.Release.ID, err)
	}
	mc.Full = r
	mc.Score(c.Locals, im.Prefs)
	c.Choice = withRelease(r, resp, source, c.Locals)
	return nil
}

// AsIs makes the proposal unmatched.
func (c *Candidate) AsIs() { c.Choice = asIs(len(c.Locals)) }

// Search runs a release search by the files' album title and artist,
// once per candidate, looks up the results whose track count matches to
// compare durations, and ranks them.
func (im *Importer) Search(ctx context.Context, c *Candidate) error {
	if c.Searched {
		return nil
	}
	c.Searched = true
	snaps := make([]meta.TrackTags, len(c.Locals))
	for i, l := range c.Locals {
		snaps[i] = meta.TrackTags{Tags: l.Tags}
	}
	m := meta.FromTags(snaps)
	results, err := im.MB.SearchReleases(ctx, m.Album, m.AlbumArtist)
	if err != nil {
		return err
	}
	lookups := 0
	for i := range results {
		r := &results[i]
		if slices.ContainsFunc(c.Candidates, func(o *match.Candidate) bool { return o.Release.ID == r.ID }) {
			continue
		}
		mc := &match.Candidate{Release: r, Source: SourceSearch}
		mc.Score(c.Locals, im.Prefs)
		if mc.CountDiff == 0 && lookups < maxLookups {
			lookups++
			if full, _, err := im.MB.Release(ctx, r.ID, 0); err == nil {
				full.Score = r.Score
				mc.Full = full
				mc.Score(c.Locals, im.Prefs)
			}
		}
		c.Candidates = append(c.Candidates, mc)
	}
	match.Rank(c.Candidates)
	return nil
}

// SetDisposition decides an undecided or mapped file: Mapped with a
// release track ID, LocalTrack, or SkipFile.
func (c *Candidate) SetDisposition(i int, disp, releaseTrack string) {
	ch := c.Choice
	ch.Disp[i] = disp
	ch.Map.Tracks[i], ch.Map.By[i] = "", ""
	if disp == Mapped {
		ch.Map.Tracks[i], ch.Map.By[i] = releaseTrack, match.ByHand
	}
}

// Diff is a field where a file differs from policy applied to the
// fetched release: "file → MB" in an in-place review.
type Diff struct {
	// Track is the file index, or -1 for an album field.
	Track       int
	Field       meta.Field
	File, MB    string
	FileValues  []string
	Description string
}

// Key identifies the difference for Choice.Decided.
func (d Diff) Key() string {
	return pinKey(sql.NullInt64{Int64: TrackID(d.Track), Valid: d.Track >= 0}, d.Field.Name)
}

// Pin is the pin keeping the file's value.
func (d Diff) Pin() dbq.Pin {
	p := dbq.Pin{AlbumID: -1, Field: d.Field.Name, Value: d.File}
	if d.Track >= 0 {
		p.TrackID = sql.NullInt64{Int64: TrackID(d.Track), Valid: true}
	}
	return p
}

// Keep pins a difference's file value, or with keep false records that
// MusicBrainz wins.
func (c *Candidate) Keep(d Diff, keep bool) {
	ch := c.Choice
	if ch.Decided == nil {
		ch.Decided = map[string]bool{}
	}
	ch.Decided[d.Key()] = true
	p := d.Pin()
	ch.Pins = slices.DeleteFunc(ch.Pins, func(o dbq.Pin) bool { return o.Field == p.Field && o.TrackID == p.TrackID })
	if keep {
		ch.Pins = append(ch.Pins, p)
	}
}

// AddPins records pin changes from an Edit.
func (c *Candidate) AddPins(pins, unpins []dbq.Pin) {
	ch := c.Choice
	if ch.Unpinned == nil {
		ch.Unpinned = map[string]bool{}
	}
	same := func(p dbq.Pin) func(dbq.Pin) bool {
		return func(o dbq.Pin) bool { return o.Field == p.Field && o.TrackID == p.TrackID }
	}
	for _, p := range unpins {
		ch.Pins = slices.DeleteFunc(ch.Pins, same(p))
		ch.Unpinned[pinKey(p.TrackID, p.Field)] = true
	}
	for _, p := range pins {
		ch.Pins = slices.DeleteFunc(ch.Pins, same(p))
		p.AlbumID = -1
		ch.Pins = append(ch.Pins, p)
		delete(ch.Unpinned, pinKey(p.TrackID, p.Field))
	}
}

func sameValue(f meta.Field, a, b string) bool {
	switch f.Type {
	case meta.Int:
		return meta.ParseInt(a) == meta.ParseInt(b)
	case meta.Bool:
		return meta.ParseBool(a) == meta.ParseBool(b)
	default:
		return a == b
	}
}

// Ready reports whether the candidate's files were read, so it can be
// matched and planned.
func (c *Candidate) Ready() bool { return c.base != nil }

// Files lists the candidate's audio files, aligned with Locals.
func (c *Candidate) Files() []string {
	out := make([]string, len(c.Read.Files))
	for i, f := range c.Read.Files {
		out[i] = f.Path
	}
	return out
}

// Unclaim releases the directory the candidate's proposal reserved, for a
// proposal that was not imported.
func (im *Importer) Unclaim(c *Candidate, others map[string]string) {
	if c.claim != "" && others[c.claim] == c.Dir {
		delete(others, c.claim)
	}
	c.claim = ""
}
