package fix

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"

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
// operations. What was done is recorded; the next fix finishes the rest.
var ErrInterrupted = errors.New("interrupted")

// errChanged refuses a file that changed after the change screen.
var errChanged = errors.New("changed since the change screen; run fix again to review it")

// Executor applies plans.
type Executor struct {
	Root fsafe.Root
	DB   *db.DB
	// Done counts file operations, for the summary.
	Done int
}

// Apply carries out a plan without errors. Cancelling ctx stops before
// the next file operation; the one in flight finishes.
func (e *Executor) Apply(ctx context.Context, p *Plan) error {
	if len(p.Errs) > 0 {
		return fmt.Errorf("album has errors: %s", p.Errs[0])
	}
	work := context.WithoutCancel(ctx)
	if p.Missing {
		if err := e.DB.Q.DeleteAlbum(work, p.Album.ID); err != nil {
			return fmt.Errorf("drop %s: %w", p.Album.Path, err)
		}
		return nil
	}

	if err := e.recordAudio(work, p); err != nil {
		return err
	}
	if p.Measure {
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		if err := e.measure(work, p); err != nil {
			return err
		}
	}
	if p.Cover != nil {
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		if err := e.writeCover(p); err != nil {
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
			return fmt.Errorf("%s: %w", path.Join(p.From, tp.From), err)
		}
		e.Done++
	}
	if ctx.Err() != nil {
		return ErrInterrupted
	}
	if err := e.moveDir(work, p); err != nil {
		return err
	}
	return e.renames(ctx, work, p)
}

// recordAudio records each re-ripped track's new audio and drops its
// stored ReplayGain.
func (e *Executor) recordAudio(ctx context.Context, p *Plan) error {
	return e.DB.Tx(ctx, func(q *dbq.Queries) error {
		for _, tp := range p.Tracks {
			if !tp.AudioChanged {
				continue
			}
			a := tp.File.Audio
			if err := q.UpdateTrackAudio(ctx, dbq.UpdateTrackAudioParams{
				AudioID: tp.Audio, LengthMs: a.Length.Milliseconds(), SampleRate: int64(a.SampleRate),
				BitDepth: int64(a.BitDepth), Channels: int64(a.Channels), ID: tp.Track.ID,
			}); err != nil {
				return fmt.Errorf("record audio of %s: %w", tp.From, err)
			}
			if err := q.DeleteGain(ctx, tp.Track.ID); err != nil {
				return fmt.Errorf("drop gain of %s: %w", tp.From, err)
			}
			tp.Track.AudioID = tp.Audio
		}
		return nil
	})
}

// measure runs rsgain over the album, records the results, and works out
// which tracks the new gain tags change.
func (e *Executor) measure(ctx context.Context, p *Plan) error {
	files := make([]string, len(p.Tracks))
	for i, tp := range p.Tracks {
		abs, err := e.Root.Abs(path.Join(p.From, tp.From))
		if err != nil {
			return err
		}
		files[i] = abs
	}
	results, err := rsgain.Measure(ctx, files)
	if err != nil {
		return fmt.Errorf("measure ReplayGain: %w", err)
	}
	now := catalog.Now()
	err = e.DB.Tx(ctx, func(q *dbq.Queries) error {
		for i, r := range results {
			tp := p.Tracks[i]
			if err := q.PutGain(ctx, dbq.PutGainParams{
				TrackID: tp.Track.ID, AudioID: tp.Audio, SettingsKey: rsgain.SettingsKey,
				TrackGain: r.TrackGain, TrackPeak: r.TrackPeak, AlbumGain: r.AlbumGain, AlbumPeak: r.AlbumPeak,
				MeasuredAt: now,
			}); err != nil {
				return fmt.Errorf("record gain of %s: %w", tp.From, err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	p.Measure = false
	for i, r := range results {
		tp := p.Tracks[i]
		addGain(tp.Tags, r)
		tp.Retag = !sameTags(tp.File.Tags, tp.Tags) || !samePictures(tp.File, p.EmbedHash)
	}
	return nil
}

// writeCover publishes a cover file taken from embedded art, never
// replacing a file.
func (e *Executor) writeCover(p *Plan) error {
	stage, err := e.Root.Stage()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	staged := filepath.Join(stage, p.Cover.Name)
	if err := fsafe.WriteFile(staged, p.Cover.Data); err != nil {
		return err
	}
	dst, err := e.Root.Abs(path.Join(p.From, p.Cover.Name))
	if err != nil {
		return err
	}
	if err := fsafe.Publish(staged, dst); err != nil {
		return fmt.Errorf("write cover: %w", err)
	}
	e.Done++
	return nil
}

// retag writes a track's tags and front cover through a staged copy,
// verifies it, and renames it over the original. The original is checked
// against the change screen's reading before staging and again right
// before the rename.
func (e *Executor) retag(ctx context.Context, p *Plan, tp *TrackPlan) error {
	abs, err := e.Root.Abs(path.Join(p.From, tp.From))
	if err != nil {
		return err
	}
	if err := e.unchanged(abs, tp); err != nil {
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
	crash.Point(crash.Staged)
	if err := tags.Write(staged, tp.Tags, p.Embed); err != nil {
		return err
	}

	if err := flac.Verify(ctx, staged, tp.Audio); err != nil {
		return fmt.Errorf("staged file failed verification: %w", err)
	}
	back, err := tags.Read(staged)
	if err != nil {
		return err
	}
	if !sameTags(back.Tags, tp.Tags) || !samePictures(back, p.EmbedHash) {
		return errors.New("staged file failed verification: tags or pictures read back differ")
	}

	if err := e.unchanged(abs, tp); err != nil {
		return err
	}
	if err := os.Rename(staged, abs); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	crash.Point(crash.ContentRenamed)
	return nil
}

// unchanged refuses a file whose size or modification time differs from
// the change screen's reading.
func (e *Executor) unchanged(abs string, tp *TrackPlan) error {
	info, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	if info.Size() != tp.Size || info.ModTime().UnixNano() != tp.Mtime {
		return errChanged
	}
	return nil
}

// moveDir moves the album directory, with everything in it, to its new
// path, and records it. An album found at its new path after an
// interrupted run only needs recording.
func (e *Executor) moveDir(ctx context.Context, p *Plan) error {
	if p.Moves() {
		from, err := e.Root.Abs(p.From)
		if err != nil {
			return err
		}
		to, err := e.Root.Abs(p.Dir)
		if err != nil {
			return err
		}
		if err := e.Root.MkdirAll(path.Dir(p.Dir)); err != nil {
			return err
		}
		if err := publishDir(from, to); err != nil {
			return fmt.Errorf("move %s/: %w", p.From, err)
		}
		crash.Point(crash.PathRenamed)
		e.Done++
	}
	if p.Dir == p.Album.Path {
		return nil
	}
	if err := e.DB.Q.UpdateAlbumPath(ctx, dbq.UpdateAlbumPathParams{Path: p.Dir, ID: p.Album.ID}); err != nil {
		return fmt.Errorf("record %s/: %w", p.Dir, err)
	}
	return e.Root.RemoveEmptyDirs(path.Dir(p.Album.Path))
}

// publishDir moves an album directory. A case-only change of name on a
// case-insensitive filesystem finds the directory itself at to, and is a
// plain rename.
func publishDir(from, to string) error {
	a, err := os.Lstat(from)
	if err != nil {
		return err
	}
	if b, err := os.Lstat(to); err == nil && os.SameFile(a, b) {
		return os.Rename(from, to)
	}
	return fsafe.PublishDir(from, to)
}

// renames gives each track its file name in two passes: every file being
// renamed first moves to its temporary name, then on to its new name.
// Swaps, cycles, and case-only renames then always find the new name
// free. Each move is recorded as it completes, so no track is ever
// recorded at a name that holds another track's file; after a crash the
// planner finds a file at its temporary or new name.
func (e *Executor) renames(ctx, work context.Context, p *Plan) error {
	var moving []*TrackPlan
	for _, tp := range p.Tracks {
		switch {
		case tp.From != tp.To:
			moving = append(moving, tp)
		case tp.From != tp.Track.File:
			if err := e.recordFile(work, tp); err != nil {
				return err
			}
		}
	}
	if len(moving) == 0 {
		return nil
	}
	if ctx.Err() != nil {
		return ErrInterrupted
	}
	for _, tp := range moving {
		temp := fsafe.TempName(tp.Track.ID, path.Ext(tp.To))
		if err := e.rename(work, p, tp, temp, crash.TempRenamed); err != nil {
			return err
		}
	}
	for _, tp := range moving {
		if err := e.rename(work, p, tp, tp.To, crash.PathRenamed); err != nil {
			return err
		}
		e.Done++
	}
	return nil
}

// rename moves a track's file to name, never replacing a file, and
// records it there. A file already at name is only recorded.
func (e *Executor) rename(ctx context.Context, p *Plan, tp *TrackPlan, name, point string) error {
	if tp.From != name {
		from, err := e.Root.Abs(path.Join(p.Dir, tp.From))
		if err != nil {
			return err
		}
		to, err := e.Root.Abs(path.Join(p.Dir, name))
		if err != nil {
			return err
		}
		if err := fsafe.Publish(from, to); err != nil {
			return fmt.Errorf("rename %s: %w", tp.From, err)
		}
		crash.Point(point)
		tp.From = name
	}
	if tp.Track.File == name {
		return nil
	}
	if err := e.DB.Q.UpdateTrackFile(ctx, dbq.UpdateTrackFileParams{File: name, ID: tp.Track.ID}); err != nil {
		return fmt.Errorf("record %s: %w", name, err)
	}
	tp.Track.File = name
	return nil
}

func (e *Executor) recordFile(ctx context.Context, tp *TrackPlan) error {
	if err := e.DB.Q.UpdateTrackFile(ctx, dbq.UpdateTrackFileParams{File: tp.To, ID: tp.Track.ID}); err != nil {
		return fmt.Errorf("record %s: %w", tp.To, err)
	}
	return nil
}
