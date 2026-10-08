package export

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/belak/turnip/internal/apply"
	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/encode"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/mp3"
	"github.com/belak/turnip/internal/rsgain"
	"github.com/belak/turnip/internal/tags"
)

// ErrInterrupted reports that the context was cancelled between
// operations. Completed work is recorded; the rest is out of date.
var ErrInterrupted = apply.ErrInterrupted

// errChanged refuses an output that changed since it was observed.
var errChanged = errors.New("changed since the proposal; rerun to review it")

// Executor carries out export plans. The master is only ever read.
type Executor struct {
	Planner *Planner
	DB      *db.DB
	// Done counts completed file operations, for the summary.
	Done int
}

func (e *Executor) root() fsafe.Root { return e.Planner.Profile.Root }

// Apply executes an album's plan. Ownership transfers commit first; then
// encodes are staged, gain is measured and committed, outputs replaced in
// place, moved, and new outputs published, each recorded as soon as it is
// on disk. Cancelling ctx stops before the next operation; the one in
// flight finishes or its staging is discarded.
func (e *Executor) Apply(ctx context.Context, p *AlbumPlan) error {
	if p.Skip != "" {
		return fmt.Errorf("album is skipped: %s", p.Skip)
	}
	if len(p.Blockers) > 0 {
		return fmt.Errorf("album is blocked: %s", p.Blockers[0])
	}
	if ctx.Err() != nil {
		return ErrInterrupted
	}
	work := context.WithoutCancel(ctx)
	if err := e.transfer(work, p); err != nil {
		return err
	}
	if blockers := Destinations(e.root(), p); len(blockers) > 0 {
		return fmt.Errorf("destination changed since the proposal: %s", blockers[0])
	}
	if err := e.Record(work, p); err != nil {
		return err
	}

	stage, err := e.root().Stage()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()

	encoded := map[int]encode.Encoded{}
	pipe := e.Planner.Pipeline()
	for _, t := range p.Tracks {
		if !t.Encode {
			continue
		}
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		src, err := e.Planner.Master.Abs(t.Track.Row.Path)
		if err != nil {
			return err
		}
		enc, err := pipe.Run(ctx, src, t.Format, t.Track.Row.AudioMd5, stage, fmt.Sprintf("%03d%s", t.Index, Ext))
		if err != nil {
			if ctx.Err() != nil {
				return ErrInterrupted
			}
			return fmt.Errorf("%s: %w", t.Track.Row.Path, err)
		}
		crash.Point(crash.OutputEncoded)
		encoded[t.Index] = enc
	}

	if p.Measure {
		if err := e.measure(ctx, work, p, encoded); err != nil {
			return err
		}
	}
	var front []byte
	if p.ArtKey != "" {
		if front, err = e.Planner.Art(p); err != nil {
			return err
		}
		if fsafe.HashBytes(front) != p.ArtHash {
			return errors.New("cover image changed since the proposal; rerun to review it")
		}
	}

	// Replace existing outputs in place, then move, then publish new ones,
	// so a new output never waits on a path an old one is leaving.
	for _, t := range p.Tracks {
		if t.From == "" || (!t.Encode && !t.Retag) {
			continue
		}
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		if t.Encode {
			err = e.publishEncoded(work, t, encoded[t.Index], front, p.ArtHash)
		} else {
			err = e.retag(work, stage, t, front, p.ArtHash)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", t.From, err)
		}
	}
	if c := p.Cover; c != nil && c.Write && c.From != "" {
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		if err := e.writeCover(work, stage, p, front); err != nil {
			return err
		}
	}
	if err := e.moves(ctx, work, p); err != nil {
		return err
	}
	for _, t := range p.Tracks {
		if t.From != "" || !t.Encode {
			continue
		}
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		if err := e.publishEncoded(work, t, encoded[t.Index], front, p.ArtHash); err != nil {
			return fmt.Errorf("%s: %w", t.To, err)
		}
	}
	if c := p.Cover; c != nil && c.Write && c.From == "" {
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		if err := e.writeCover(work, stage, p, front); err != nil {
			return err
		}
	}
	return nil
}

// transfer moves forgotten outputs at paths this album claims to its items.
func (e *Executor) transfer(ctx context.Context, p *AlbumPlan) error {
	if len(p.Transfers) == 0 {
		return nil
	}
	err := e.DB.Tx(ctx, func(q *dbq.Queries) error {
		for _, tr := range p.Transfers {
			if err := q.TransferOutput(ctx, dbq.TransferOutputParams{
				TrackID: nullID(tr.TrackID), AlbumID: nullID(tr.AlbumID), ID: tr.Output.ID,
			}); err != nil {
				return fmt.Errorf("transfer %s: %w", tr.Output.Path, err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	p.Transfers = nil
	return nil
}

func nullID(id int64) sql.NullInt64 {
	return sql.NullInt64{Int64: id, Valid: id != 0}
}

// Record records outputs found verified: a write that was published but
// not recorded, a move found done, or a changed stat over unchanged
// content. Emptied directories a recovered move left are removed.
func (e *Executor) Record(ctx context.Context, p *AlbumPlan) error {
	for _, t := range p.Tracks {
		if t.Record {
			if err := e.verified(ctx, t.Output, t.obs); err != nil {
				return err
			}
			t.Record = false
		}
	}
	if c := p.Cover; c != nil && c.Record {
		if err := e.verified(ctx, c.Output, c.obs); err != nil {
			return err
		}
		c.Record = false
	}
	return nil
}

// verified records an output as applied at obs's path and stat.
func (e *Executor) verified(ctx context.Context, o *dbq.Output, obs outputObs) error {
	old := o.Path
	if err := e.DB.Q.UpdateOutputVerified(ctx, dbq.UpdateOutputVerifiedParams{
		Path: obs.path, Mtime: obs.mtime, ObservedAt: catalog.Now(), ID: o.ID,
	}); err != nil {
		return fmt.Errorf("record %s: %w", obs.path, err)
	}
	o.Path, o.State, o.Mtime, o.PrevHash = obs.path, Applied, obs.mtime, ""
	if old != obs.path {
		return e.root().RemoveEmptyDirs(filepath.Dir(old))
	}
	return nil
}

// measure runs rsgain over the album's MP3s, the new encodes in staging
// and the rest where they are, commits the results, and then decides
// retags from the new gain tags.
func (e *Executor) measure(ctx, work context.Context, p *AlbumPlan, encoded map[int]encode.Encoded) error {
	files := make([]string, len(p.Tracks))
	for i, t := range p.Tracks {
		if enc, ok := encoded[t.Index]; ok {
			files[i] = enc.Path
			continue
		}
		if err := e.precondition(t.obs); err != nil {
			return fmt.Errorf("%s: %w", t.From, err)
		}
		files[i] = filepath.Join(e.root().Path, t.From)
	}
	if ctx.Err() != nil {
		return ErrInterrupted
	}
	results, err := rsgain.Measure(ctx, files)
	if err != nil {
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		return fmt.Errorf("measure ReplayGain: %w", err)
	}
	now := catalog.Now()
	err = e.DB.Tx(work, func(q *dbq.Queries) error {
		for i, r := range results {
			if err := q.SetOutputAnalysis(work, dbq.SetOutputAnalysisParams{
				TrackID: p.Tracks[i].Track.Row.ID, Profile: e.Planner.Profile.Name, SettingsKey: rsgain.SettingsKey,
				AlbumKey: p.AlbumKey, TrackGain: r.TrackGain, TrackPeak: r.TrackPeak,
				AlbumGain: r.AlbumGain, AlbumPeak: r.AlbumPeak, MeasuredAt: now,
			}); err != nil {
				return fmt.Errorf("record output analysis: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	crash.Point(crash.OutputMeasured)

	for i, t := range p.Tracks {
		t.Tags = catalog.WithAnalysis(p.Meta.Tags(p.Meta.Tracks[t.Index]), results[i])
		if t.Encode || t.Output == nil {
			continue
		}
		stored, _ := catalog.DecodeTags(t.Output.Tags)
		if !t.Retag {
			t.Changes = TagChanges(stored, t.Tags, t.Output.Art, p.ArtHash, false)
			t.Retag = len(t.Changes) > 0
		}
	}
	p.Measure = false
	return nil
}

// precondition rereads an output's stat, hashing it when that changed,
// and refuses one whose content differs from obs.
func (e *Executor) precondition(obs outputObs) error {
	abs, err := e.root().Abs(obs.path)
	if err != nil {
		return err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errChanged
	}
	if info.Size() == obs.size && info.ModTime().UnixNano() == obs.mtime {
		return nil
	}
	h, _, err := fsafe.Hash(abs)
	if err != nil {
		return err
	}
	if h != obs.hash {
		return errChanged
	}
	return nil
}

// verifyOutput reads an MP3 back: its tags must equal want, its only
// picture must be front (or none), and its MPEG frames must hash to
// frames.
func verifyOutput(path string, want map[string][]string, front []byte, frames string) error {
	back, err := tags.Read(path)
	if err != nil {
		return err
	}
	if !catalog.SameTags(back.Tags, want) {
		return fmt.Errorf("tags read back differ in %v", catalog.TagDiff(back.Tags, want))
	}
	if !slices.Equal(back.Front, front) || len(back.Images) != min(len(front), 1) {
		return errors.New("embedded art read back differs")
	}
	got, err := mp3.FrameHash(path)
	if err != nil {
		return err
	}
	if got != frames {
		return errors.New("MPEG audio frames changed while tagging")
	}
	return nil
}

// publishEncoded tags a staged encode, verifies it, and publishes it.
func (e *Executor) publishEncoded(ctx context.Context, t *TrackPlan, enc encode.Encoded, front []byte, artHash string) error {
	if enc.Path == "" {
		return errors.New("no staged encode")
	}
	if err := tags.WriteOutput(enc.Path, t.Tags, front); err != nil {
		return err
	}
	if err := verifyOutput(enc.Path, t.Tags, front, enc.FrameHash); err != nil {
		return fmt.Errorf("encoded file failed verification: %w", err)
	}
	return e.publish(ctx, t, enc.Path, t.Key.String(), artHash, enc.FrameHash)
}

// retag rewrites an existing output's tags and art through a staged copy.
// The copy's MPEG frames must hash as recorded before and after.
func (e *Executor) retag(ctx context.Context, stage string, t *TrackPlan, front []byte, artHash string) error {
	if err := e.precondition(t.obs); err != nil {
		return err
	}
	abs, err := e.root().Abs(t.From)
	if err != nil {
		return err
	}
	staged := filepath.Join(stage, fmt.Sprintf("%03d-retag%s", t.Index, Ext))
	if err := fsafe.Copy(abs, staged); err != nil {
		return err
	}
	frames, err := mp3.FrameHash(staged)
	if err != nil {
		return err
	}
	if frames != t.Output.FrameHash {
		return fmt.Errorf("audio frames differ from the recorded output: %w", errChanged)
	}
	if err := tags.WriteOutput(staged, t.Tags, front); err != nil {
		return err
	}
	if err := verifyOutput(staged, t.Tags, front, frames); err != nil {
		return fmt.Errorf("retagged file failed verification: %w", err)
	}
	return e.publish(ctx, t, staged, t.Output.EncodeKey, artHash, frames)
}

// publish puts a verified staged audio output in place: over the existing
// output when there is one, otherwise at the desired path without
// replacing anything. The row is pending, with the content it expects,
// from just before the rename until the result is recorded.
func (e *Executor) publish(ctx context.Context, t *TrackPlan, staged, key, artHash, frames string) error {
	hash, size, err := fsafe.Hash(staged)
	if err != nil {
		return err
	}
	o := &dbq.Output{
		Profile: e.Planner.Profile.Name, Kind: Audio, TrackID: nullID(t.Track.Row.ID),
		EncodeKey: key, Tags: catalog.EncodeTags(t.Tags), Art: artHash,
		Hash: hash, FrameHash: frames, Size: size,
	}
	obs, err := e.place(ctx, t.Output, o, t.From, t.To, t.obs, staged)
	if err != nil {
		return err
	}
	t.Output, t.obs, t.From = o, obs, obs.path
	t.Encode, t.Retag = false, false
	return nil
}

// place records o as pending at its target, renames staged there, and
// records it applied. old is the existing row, nil for a new output; from
// is where its current content is, "" when there is none.
func (e *Executor) place(ctx context.Context, old, o *dbq.Output, from, to string, obs outputObs, staged string) (outputObs, error) {
	target, replace := from, from != ""
	if !replace {
		target = to
	}
	abs, err := e.root().Abs(target)
	if err != nil {
		return obs, err
	}
	prev := ""
	if replace {
		if err := e.precondition(obs); err != nil {
			return obs, err
		}
		prev = obs.hash
	} else if err := e.root().MkdirAll(filepath.Dir(target)); err != nil {
		return obs, err
	}

	o.Path, o.State, o.PrevHash, o.ObservedAt = target, Pending, prev, catalog.Now()
	if old == nil {
		id, err := e.DB.Q.InsertOutput(ctx, dbq.InsertOutputParams{
			Profile: o.Profile, Kind: o.Kind, TrackID: o.TrackID, AlbumID: o.AlbumID, Path: target,
			EncodeKey: o.EncodeKey, Tags: o.Tags, Art: o.Art, Hash: o.Hash, FrameHash: o.FrameHash,
			Size: o.Size, ObservedAt: o.ObservedAt,
		})
		if err != nil {
			return obs, fmt.Errorf("record %s: %w", target, err)
		}
		o.ID = id
	} else {
		o.ID = old.ID
		if err := e.DB.Q.UpdateOutputPending(ctx, dbq.UpdateOutputPendingParams{
			Path: target, EncodeKey: o.EncodeKey, Tags: o.Tags, Art: o.Art, Hash: o.Hash,
			FrameHash: o.FrameHash, Size: o.Size, PrevHash: prev, ObservedAt: o.ObservedAt, ID: o.ID,
		}); err != nil {
			return obs, fmt.Errorf("record %s: %w", target, err)
		}
	}

	if replace {
		// Recheck the original right before replacing it.
		if err := e.precondition(obs); err != nil {
			return obs, err
		}
		err = os.Rename(staged, abs)
	} else {
		err = fsafe.Publish(staged, abs)
	}
	if err != nil {
		return obs, fmt.Errorf("publish: %w", err)
	}
	crash.Point(crash.OutputPublished)
	e.Done++

	info, err := os.Lstat(abs)
	if err != nil {
		return obs, err
	}
	if info.Size() != o.Size {
		return obs, errors.New("published file does not match the staged one")
	}
	now := outputObs{path: target, size: info.Size(), mtime: info.ModTime().UnixNano(), hash: o.Hash, intact: true}
	if err := e.verified(ctx, o, now); err != nil {
		return obs, err
	}
	return now, nil
}

// writeCover stages, verifies, and publishes the album's cover.jpg: a
// baseline JPEG no wider than the profile's art_max, the image embedded in
// its tracks.
func (e *Executor) writeCover(ctx context.Context, stage string, p *AlbumPlan, front []byte) error {
	c := p.Cover
	staged := filepath.Join(stage, CoverName)
	if err := fsafe.WriteFile(staged, front); err != nil {
		return err
	}
	data, err := os.ReadFile(staged)
	if err != nil {
		return err
	}
	info, err := art.Inspect(data)
	if err != nil || info.Format != art.JPEG || info.Progressive || info.Width > e.Planner.Profile.ArtMax ||
		fsafe.HashBytes(data) != p.ArtHash {
		return fmt.Errorf("%s: staged cover failed verification", c.To)
	}
	o := &dbq.Output{
		Profile: e.Planner.Profile.Name, Kind: Cover, AlbumID: nullID(p.Album.Row.ID),
		EncodeKey: p.ArtKey, Tags: "{}", Hash: p.ArtHash, Size: int64(len(data)),
	}
	obs, err := e.place(ctx, c.Output, o, c.From, c.To, c.obs, staged)
	if err != nil {
		return fmt.Errorf("%s: %w", c.To, err)
	}
	c.Output, c.obs, c.From, c.Write = o, obs, obs.path, false
	return nil
}

type move struct {
	o        *dbq.Output
	obs      *outputObs
	from, to string
	done     func(from string)
}

// moves renames every output whose path changes, ordering them so each
// moves only once its destination is free. A path change is always a
// move, never a re-encode.
func (e *Executor) moves(ctx, work context.Context, p *AlbumPlan) error {
	var pending []move
	for _, t := range p.Tracks {
		if t.Move() {
			pending = append(pending, move{o: t.Output, obs: &t.obs, from: t.From, to: t.To, done: func(s string) { t.From = s }})
		}
	}
	if c := p.Cover; c != nil && c.Move() {
		pending = append(pending, move{o: c.Output, obs: &c.obs, from: c.From, to: c.To, done: func(s string) { c.From = s }})
	}
	for len(pending) > 0 {
		var next []move
		for _, m := range pending {
			if ctx.Err() != nil {
				return ErrInterrupted
			}
			free, err := e.destFree(m)
			if err != nil {
				return err
			}
			if !free {
				next = append(next, m)
				continue
			}
			if err := e.rename(work, m); err != nil {
				return fmt.Errorf("%s: %w", m.from, err)
			}
			m.done(m.to)
			e.Done++
		}
		if len(next) == len(pending) {
			return fmt.Errorf("cannot move %s: destination %s exists", next[0].from, next[0].to)
		}
		pending = next
	}
	return nil
}

func (e *Executor) destFree(m move) (bool, error) {
	abs, err := e.root().Abs(m.to)
	if err != nil {
		return false, err
	}
	exists, err := fsafe.Exists(abs)
	if err != nil || !exists {
		return !exists, err
	}
	// A case-only rename, or the second name an interrupted publish left.
	return sameFile(e.root(), m.from, m.to), nil
}

// rename moves one output without replacing anything, verifies its size
// and content, removes the directories it emptied, and records it.
func (e *Executor) rename(ctx context.Context, m move) error {
	from, err := e.root().Abs(m.from)
	if err != nil {
		return err
	}
	to, err := e.root().Abs(m.to)
	if err != nil {
		return err
	}
	if err := e.precondition(*m.obs); err != nil {
		return err
	}
	if err := e.root().MkdirAll(filepath.Dir(m.to)); err != nil {
		return err
	}
	before, size, err := fsafe.Hash(from)
	if err != nil {
		return err
	}
	if before != m.o.Hash {
		return errChanged
	}
	same, extraLink, err := fsafe.Linked(from, to)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	switch {
	case same && extraLink:
		err = os.Remove(from)
	case same:
		err = os.Rename(from, to)
	default:
		err = fsafe.Publish(from, to)
	}
	if err != nil {
		return err
	}
	crash.Point(crash.OutputMoved)

	after, afterSize, err := fsafe.Hash(to)
	if err != nil {
		return err
	}
	if after != before || afterSize != size {
		return errors.New("moved file does not match the original")
	}
	info, err := os.Lstat(to)
	if err != nil {
		return err
	}
	now := outputObs{path: m.to, size: info.Size(), mtime: info.ModTime().UnixNano(), hash: after, intact: true}
	if err := e.root().RemoveEmptyDirs(filepath.Dir(m.from)); err != nil {
		return err
	}
	if err := e.verified(ctx, m.o, now); err != nil {
		return err
	}
	*m.obs = now
	return nil
}

// Prune deletes a forgotten item's output and its row, then the
// directories that emptied. A file that is not the one Turnip wrote stays:
// a pending output's content is checked again right before deleting it.
func (e *Executor) Prune(ctx context.Context, pr *Prune) error {
	o := pr.Output
	dir := filepath.Dir(o.Path)
	if !pr.Missing && !pr.Keep {
		abs, err := e.root().Abs(o.Path)
		if err != nil {
			return err
		}
		info, err := os.Lstat(abs)
		switch {
		case os.IsNotExist(err):
		case err != nil:
			return err
		case !info.Mode().IsRegular():
			return fmt.Errorf("%s: not a regular file; left in place", o.Path)
		default:
			if o.State == Pending {
				if h, _, err := fsafe.Hash(abs); err != nil || h != o.Hash {
					pr.Keep = true
					break
				}
			}
			if err := os.Remove(abs); err != nil {
				return fmt.Errorf("prune %s: %w", o.Path, err)
			}
			crash.Point(crash.OutputPruned)
			e.Done++
		}
	}
	if err := e.DB.Q.DeleteOutput(ctx, o.ID); err != nil {
		return fmt.Errorf("drop %s: %w", o.Path, err)
	}
	if pr.Keep {
		return nil
	}
	return e.root().RemoveEmptyDirs(dir)
}
