package apply

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/rsgain"
	"github.com/belak/turnip/internal/tags"
)

// ErrInterrupted reports that the context was cancelled between file
// operations. Work done so far is recorded; the rest is out of date.
var ErrInterrupted = errors.New("interrupted")

// Executor carries out plans.
type Executor struct {
	Root fsafe.Root
	DB   *db.DB
	// Done counts completed file operations, for the summary.
	Done int
}

// Apply executes a plan that has no blockers or unresolved conflicts. Each
// file operation is recorded as soon as it completes. Cancelling ctx stops
// before the next operation; the one in flight finishes.
func (e *Executor) Apply(ctx context.Context, p *Plan) error {
	if len(p.Blockers) > 0 {
		return fmt.Errorf("album is blocked: %s", p.Blockers[0])
	}
	if len(p.Conflicts()) > 0 {
		return errors.New("album has unresolved conflicts")
	}
	// The operation in flight finishes even if ctx is cancelled.
	work := context.WithoutCancel(ctx)

	if p.Measure {
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		if err := e.measure(work, p); err != nil {
			return err
		}
	}

	if err := e.record(work, p); err != nil {
		return err
	}

	if p.Cover != nil {
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		if err := e.cover(work, p); err != nil {
			return err
		}
	}

	for _, tp := range p.Tracks {
		if !tp.Retag {
			continue
		}
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		if err := e.retag(work, p, tp); err != nil {
			return fmt.Errorf("%s: %w", tp.From, err)
		}
		e.Done++
	}

	if err := e.moves(ctx, work, p); err != nil {
		return err
	}

	for _, a := range p.Sidecars {
		if a.Drop {
			if err := e.DB.Q.DeleteAsset(work, a.ID); err != nil {
				return fmt.Errorf("drop sidecar: %w", err)
			}
		}
	}
	return nil
}

// measure runs rsgain over the album and commits the results before any
// file is written, then folds them into the desired tags.
func (e *Executor) measure(ctx context.Context, p *Plan) error {
	files := make([]string, len(p.Tracks))
	for i, tp := range p.Tracks {
		files[i] = filepath.Join(e.Root.Path, tp.From)
	}
	results, err := rsgain.Measure(ctx, files)
	if err != nil {
		return err
	}
	now := catalog.Now()
	err = e.DB.Tx(ctx, func(q *dbq.Queries) error {
		for i, tp := range p.Tracks {
			r := results[i]
			if err := q.SetAnalysis(ctx, dbq.SetAnalysisParams{
				TrackID: tp.Track.Row.ID, SettingsKey: rsgain.SettingsKey,
				TrackGain: r.TrackGain, TrackPeak: r.TrackPeak,
				AlbumGain: r.AlbumGain, AlbumPeak: r.AlbumPeak, MeasuredAt: now,
			}); err != nil {
				return fmt.Errorf("record analysis: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	for i, tp := range p.Tracks {
		tp.Tags = catalog.WithAnalysis(tp.Tags, results[i])
		if tp.Obs.Art == p.EmbedHash && catalog.SameTags(tp.Obs.Tags, tp.Tags) {
			tp.Retag, tp.Record = false, true
			continue
		}
		tp.Retag = true
		tp.Changes = diff(tp.Obs, tp.Tags, p.EmbedHash)
	}
	p.Measure = false
	return nil
}

// record marks files that already match desired state as applied.
func (e *Executor) record(ctx context.Context, p *Plan) error {
	for _, tp := range p.Tracks {
		if !tp.Record {
			continue
		}
		if err := e.DB.Q.UpdateTrackApplied(ctx, dbq.UpdateTrackAppliedParams{
			Path: tp.From, AppliedTags: catalog.EncodeTags(tp.Tags), AppliedArt: p.EmbedHash,
			ObservedSize: tp.Obs.Size, ObservedMtime: tp.Obs.Mtime,
			ObservedTags: catalog.EncodeTags(tp.Obs.Tags), ObservedArt: tp.Obs.Art,
			ObservedAt: catalog.Now(), ID: tp.Track.Row.ID,
		}); err != nil {
			return fmt.Errorf("record %s: %w", tp.From, err)
		}
	}
	for _, a := range p.Sidecars {
		if a.Drop {
			continue
		}
		if !a.Accept {
			// Found at its new path after a crash before recording it.
			if row := assetRow(p.Album, a.ID); row != nil && row.Path != a.From {
				if err := e.DB.Q.UpdateAssetPath(ctx, dbq.UpdateAssetPathParams{Path: a.From, ID: a.ID}); err != nil {
					return fmt.Errorf("record %s: %w", a.From, err)
				}
			}
			continue
		}
		if err := e.DB.Q.UpdateAssetApplied(ctx, dbq.UpdateAssetAppliedParams{
			Path: a.From, Hash: a.Obs.Hash, ObservedSize: a.Obs.Size, ObservedMtime: a.Obs.Mtime,
			ObservedAt: catalog.Now(), ID: a.ID,
		}); err != nil {
			return fmt.Errorf("record %s: %w", a.From, err)
		}
	}
	return nil
}

// cover rewrites the cover in place when the art policy changes it, and
// records its content and embedded hash.
func (e *Executor) cover(ctx context.Context, p *Plan) error {
	a := p.Cover
	abs, err := e.Root.Abs(a.From)
	if err != nil {
		return err
	}
	hash, obs := a.Obs.Hash, a.Obs
	if a.Rewrite {
		now, err := ObserveAsset(e.Root, dbq.Asset{}, a.From, true)
		if err != nil {
			return err
		}
		if now.Hash != a.Obs.Hash {
			return fmt.Errorf("%s changed since the proposal", a.From)
		}
		stage, err := e.Root.Stage()
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(stage) }()
		staged := filepath.Join(stage, filepath.Base(abs))
		if err := fsafe.WriteFile(staged, a.Data); err != nil {
			return err
		}
		data, err := os.ReadFile(staged)
		if err != nil {
			return err
		}
		if _, err := art.Inspect(data); err != nil || fsafe.HashBytes(data) != fsafe.HashBytes(a.Data) {
			return fmt.Errorf("%s: staged cover failed verification", a.From)
		}
		if err := os.Rename(staged, abs); err != nil {
			return fmt.Errorf("publish cover: %w", err)
		}
		crash.Point(crash.ContentRenamed)
		e.Done++
		hash = fsafe.HashBytes(a.Data)
		obs, err = ObserveAsset(e.Root, dbq.Asset{}, a.From, false)
		if err != nil {
			return err
		}
	}

	row := assetRow(p.Album, a.ID)
	if !a.Rewrite && !a.Accept && row != nil && row.EmbedHash == p.EmbedHash && row.Path == a.From {
		return nil
	}
	return e.DB.Q.UpdateAssetApplied(ctx, dbq.UpdateAssetAppliedParams{
		Path: a.From, Hash: hash, EmbedHash: p.EmbedHash, ObservedSize: obs.Size,
		ObservedMtime: obs.Mtime, ObservedAt: catalog.Now(), ID: a.ID,
	})
}

func assetRow(a *catalog.Album, id int64) *dbq.Asset {
	for i := range a.Assets {
		if a.Assets[i].ID == id {
			return &a.Assets[i]
		}
	}
	return nil
}

// retag writes a track's desired tags and art through a staged copy, then
// renames it over the original.
func (e *Executor) retag(ctx context.Context, p *Plan, tp *TrackPlan) error {
	abs, err := e.Root.Abs(tp.From)
	if err != nil {
		return err
	}
	now, err := e.precondition(ctx, tp)
	if err != nil {
		return err
	}

	stage, err := e.Root.Stage()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	staged := filepath.Join(stage, filepath.Base(abs))
	if err := fsafe.Copy(abs, staged); err != nil {
		return err
	}
	if err := tags.Write(staged, tp.Tags, p.Embed, now.FrontIndex); err != nil {
		return err
	}

	if err := flac.Verify(ctx, staged, tp.Track.Row.AudioMd5); err != nil {
		return fmt.Errorf("staged file failed verification: %w", err)
	}
	back, err := tags.Read(staged)
	if err != nil {
		return err
	}
	backArt := ""
	if back.Front != nil {
		backArt = fsafe.HashBytes(back.Front)
	}
	if !catalog.SameTags(back.Tags, tp.Tags) || backArt != p.EmbedHash {
		return fmt.Errorf("staged file failed verification: tags read back differ in %v", catalog.TagDiff(back.Tags, tp.Tags))
	}

	// Recheck the original right before replacing it.
	info, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	if info.Size() != now.Size || info.ModTime().UnixNano() != now.Mtime {
		return errors.New("changed while being written (outside edit); rerun to review it")
	}
	if err := os.Rename(staged, abs); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	crash.Point(crash.ContentRenamed)

	info, err = os.Lstat(abs)
	if err != nil {
		return err
	}
	return e.DB.Q.UpdateTrackApplied(ctx, dbq.UpdateTrackAppliedParams{
		Path: tp.From, AppliedTags: catalog.EncodeTags(tp.Tags), AppliedArt: p.EmbedHash,
		ObservedSize: info.Size(), ObservedMtime: info.ModTime().UnixNano(),
		ObservedTags: catalog.EncodeTags(back.Tags), ObservedArt: backArt,
		ObservedAt: catalog.Now(), ID: tp.Track.Row.ID,
	})
}

// precondition rereads a track before Turnip changes it. If it differs
// from what the plan saw, the fresh observation is cached so the next run
// shows the outside edit, and the change is refused.
func (e *Executor) precondition(ctx context.Context, tp *TrackPlan) (TrackObs, error) {
	now, err := ReadTrack(e.Root, tp.Track, tp.From)
	if err != nil {
		return now, err
	}
	if now.Missing {
		return now, errors.New("missing")
	}
	if !now.Same(tp.Obs) {
		if err := e.DB.Q.UpdateTrackObserved(ctx, dbq.UpdateTrackObservedParams{
			ObservedSize: now.Size, ObservedMtime: now.Mtime, ObservedTags: catalog.EncodeTags(now.Tags),
			ObservedArt: now.Art, ObservedAt: catalog.Now(), ID: tp.Track.Row.ID,
		}); err != nil {
			return now, err
		}
		return now, errors.New("changed since the proposal (outside edit); rerun to review it")
	}
	return now, nil
}

type move struct {
	from, to string
	// pre checks the file just before it moves.
	pre    func(ctx context.Context) error
	record func(ctx context.Context, q *dbq.Queries) error
}

// moves renames every file whose path changes, ordering them so a file
// moves only once its destination is free, then removes directories they
// emptied.
func (e *Executor) moves(ctx, work context.Context, p *Plan) error {
	var pending []move
	for _, tp := range p.Tracks {
		if tp.Move() {
			id, to := tp.Track.Row.ID, tp.To
			pending = append(pending, move{
				from: tp.From, to: tp.To,
				pre: func(ctx context.Context) error {
					if tp.Retag {
						return nil // just written and verified
					}
					_, err := e.precondition(ctx, tp)
					return err
				},
				record: func(ctx context.Context, q *dbq.Queries) error {
					return q.UpdateTrackPath(ctx, dbq.UpdateTrackPathParams{Path: to, ID: id})
				},
			})
		}
	}
	for _, a := range p.assets() {
		if a.Move() {
			id, to := a.ID, a.To
			pending = append(pending, move{from: a.From, to: a.To, record: func(ctx context.Context, q *dbq.Queries) error {
				return q.UpdateAssetPath(ctx, dbq.UpdateAssetPathParams{Path: to, ID: id})
			}})
		}
	}

	dirs := map[string]bool{}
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
			e.Done++
			dirs[filepath.Dir(m.from)] = true
		}
		if len(next) == len(pending) {
			return fmt.Errorf("cannot move %s: destination %s exists", next[0].from, next[0].to)
		}
		pending = next
	}

	for dir := range dirs {
		if err := e.Root.RemoveEmptyDirs(dir); err != nil {
			return err
		}
	}
	return nil
}

func (e *Executor) destFree(m move) (bool, error) {
	abs, err := e.Root.Abs(m.to)
	if err != nil {
		return false, err
	}
	exists, err := fsafe.Exists(abs)
	if err != nil || !exists {
		return !exists, err
	}
	// A case-only rename on a case-insensitive filesystem.
	same, err := sameFile(e.Root, m.from, m.to)
	return same, err
}

func (e *Executor) rename(ctx context.Context, m move) error {
	from, err := e.Root.Abs(m.from)
	if err != nil {
		return err
	}
	to, err := e.Root.Abs(m.to)
	if err != nil {
		return err
	}
	if m.pre != nil {
		if err := m.pre(ctx); err != nil {
			return err
		}
	}
	if err := e.Root.MkdirAll(filepath.Dir(m.to)); err != nil {
		return err
	}
	before, size, err := fsafe.Hash(from)
	if err != nil {
		return err
	}
	if err := os.Rename(from, to); err != nil {
		return err
	}
	crash.Point(crash.PathRenamed)
	after, afterSize, err := fsafe.Hash(to)
	if err != nil {
		return err
	}
	if after != before || afterSize != size {
		return errors.New("moved file does not match the original")
	}
	return e.DB.Tx(ctx, func(q *dbq.Queries) error { return m.record(ctx, q) })
}

// RecordObservations stores fresh observations from planning in the cache,
// including in preview mode. Missing files are flagged for status.
func RecordObservations(ctx context.Context, q *dbq.Queries, p *Plan) error {
	now := catalog.Now()
	for _, tp := range p.Tracks {
		row := tp.Track.Row
		switch {
		case tp.Obs.Path == "" || tp.From != row.Path:
			// Not observed, or found elsewhere after a crash and recorded
			// when applied.
		case tp.Obs.Missing:
			if row.Missing == 0 {
				if err := q.SetTrackMissing(ctx, dbq.SetTrackMissingParams{Missing: 1, ObservedAt: now, ID: row.ID}); err != nil {
					return err
				}
			}
		case tp.Obs.Fresh:
			if err := q.UpdateTrackObserved(ctx, dbq.UpdateTrackObservedParams{
				ObservedSize: tp.Obs.Size, ObservedMtime: tp.Obs.Mtime,
				ObservedTags: catalog.EncodeTags(tp.Obs.Tags), ObservedArt: tp.Obs.Art,
				ObservedAt: now, ID: row.ID,
			}); err != nil {
				return err
			}
		}
	}
	for _, a := range p.assets() {
		row := assetRow(p.Album, a.ID)
		if row == nil || a.Obs.Path == "" || a.From != row.Path {
			continue
		}
		if a.Obs.Missing {
			if row.Missing == 0 {
				if err := q.SetAssetMissing(ctx, dbq.SetAssetMissingParams{Missing: 1, ObservedAt: now, ID: a.ID}); err != nil {
					return err
				}
			}
			continue
		}
		// A changed hash keeps the old stat cached so the change is seen
		// again until it is applied.
		if a.Obs.Hash != row.Hash {
			continue
		}
		if err := q.UpdateAssetObserved(ctx, dbq.UpdateAssetObservedParams{
			ObservedSize: a.Obs.Size, ObservedMtime: a.Obs.Mtime, ObservedAt: now, ID: a.ID,
		}); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return nil
}
