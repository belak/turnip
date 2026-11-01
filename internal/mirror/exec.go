package mirror

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/encode"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/rsgain"
	"github.com/belak/turnip/internal/tags"
)

// ErrInterrupted reports that the context was cancelled between files.
// What was done is recorded; the next run finishes the rest.
var ErrInterrupted = errors.New("interrupted")

// Executor applies a mirror's plan.
type Executor struct {
	Planner *Planner
	DB      *db.DB
	// Done counts file operations, for the summary.
	Done int
}

func (e *Executor) root() fsafe.Root { return e.Planner.Mirror.Root }

func artPolicy(m Mirror) art.Policy {
	return art.Policy{EmbedMax: m.ArtMax, Quality: m.Quality}
}

// Delete removes one file and its record, then the directories that
// leaves empty.
func (e *Executor) Delete(ctx context.Context, d *Delete) error {
	abs, err := e.root().Abs(d.Path)
	if err != nil {
		return err
	}
	if err := os.Remove(abs); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete %s: %w", d.Path, err)
	}
	crash.Point(crash.OutputPruned)
	if d.Row != nil {
		if err := e.DB.Q.DeleteMirrorFile(ctx, d.Row.ID); err != nil {
			return err
		}
	}
	e.Done++
	return e.root().RemoveEmptyDirs(dirOf(d.Path))
}

// Apply carries out one album's plan: encodes in staging, ReplayGain on
// the staged and existing files, then each write, retag, and move.
// Cancelling ctx stops before the next file; the one in flight finishes.
func (e *Executor) Apply(ctx context.Context, p *AlbumPlan) error {
	if len(p.Errs) > 0 || p.Skip != "" {
		return errors.New("the album has errors")
	}
	work := context.WithoutCancel(ctx)
	stage, err := e.root().Stage()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()

	staged := map[*TrackPlan]string{}
	for i, t := range p.Tracks {
		if !t.Encode {
			continue
		}
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		out, err := e.encode(work, stage, i, t)
		if err != nil {
			return fmt.Errorf("%s: %w", t.Master, err)
		}
		staged[t] = out
		crash.Point(crash.OutputEncoded)
	}
	if p.Measure {
		if ctx.Err() != nil {
			return ErrInterrupted
		}
		if err := e.measure(work, p, staged); err != nil {
			return err
		}
	}

	var front []byte
	if e.Planner.Mirror.Embed {
		if front, err = e.Planner.Art(p); err != nil {
			return err
		}
	}
	if err := e.moves(work, p, true); err != nil {
		return err
	}
	interrupted := false
	for i, t := range p.Tracks {
		if ctx.Err() != nil {
			interrupted = true
			break
		}
		switch {
		case t.Encode:
			err = e.write(work, p, t, staged[t], front)
		case t.Retag:
			err = e.retag(work, stage, i, p, t, front)
		case t.Record && !t.Move():
			err = e.record(work, t.Row, t.From)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", t.To, err)
		}
	}
	if c := p.Cover; c != nil && !interrupted {
		if ctx.Err() != nil {
			interrupted = true
		} else if err := e.cover(work, stage, p, c); err != nil {
			return fmt.Errorf("%s: %w", c.To, err)
		}
	}
	// The files at temporary names move on even when interrupted; any
	// left unwritten are rewritten by the next run.
	if err := e.moves(work, p, false); err != nil {
		return err
	}
	if interrupted {
		return ErrInterrupted
	}
	return nil
}

// moves renames every moving file of the album in one of two passes:
// toTemp moves each to its temporary name beside it, the other pass from
// there to its new path. Writes happen between the two, so a new file
// always finds a moved file's old path free, and the second pass finds
// every new path free, swaps and cycles included.
func (e *Executor) moves(ctx context.Context, p *AlbumPlan, toTemp bool) error {
	step := func(row *dbq.MirrorFile, from *string, to string) error {
		point := crash.OutputMoved
		if toTemp {
			to, point = tempPath(row.ID, *from), crash.OutputTempMoved
		}
		if err := e.move(ctx, row, *from, to, point); err != nil {
			return fmt.Errorf("%s: %w", to, err)
		}
		*from = to
		if !toTemp {
			e.Done++
		}
		return nil
	}
	for _, t := range p.Tracks {
		if t.Move() {
			if err := step(t.Row, &t.From, t.To); err != nil {
				return err
			}
		}
	}
	if c := p.Cover; c != nil && c.Move() {
		return step(c.Row, &c.From, c.To)
	}
	return nil
}

// tempPath is the temporary path of the mirror file recorded with id
// while it moves from rel: beside it, so the move stays a rename within
// one directory. A file already at its temporary path keeps it.
func tempPath(id int64, rel string) string {
	if fsafe.IsTempName(path.Base(rel)) {
		return rel
	}
	return path.Join(path.Dir(rel), fsafe.TempName(id, path.Ext(rel)))
}

// encode writes a track's audio into staging: an MP3 through the encode
// pipeline, or a verified copy of the master FLAC.
func (e *Executor) encode(ctx context.Context, stage string, i int, t *TrackPlan) (string, error) {
	src, err := e.Planner.Master.Abs(t.Master)
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("%03d%s", i, e.Planner.Mirror.Ext())
	if e.Planner.Mirror.Format == config.FormatFLAC {
		out := filepath.Join(stage, name)
		if err := fsafe.Copy(src, out); err != nil {
			return "", err
		}
		if err := flac.Verify(ctx, out, t.Track.AudioID); err != nil {
			return "", fmt.Errorf("copy failed verification: %w", err)
		}
		return out, nil
	}
	pipe := encode.Pipeline{EncoderArgs: e.Planner.Mirror.Encoder, Versions: e.Planner.Versions}
	f := encode.Format{SampleRate: t.Track.SampleRate, BitDepth: t.Track.BitDepth, Channels: t.Track.Channels}
	enc, err := pipe.Run(ctx, src, f, t.Track.AudioID, stage, name)
	if err != nil {
		return "", err
	}
	return enc.Path, nil
}

// measure runs rsgain over the album's mirror files, staged or in place,
// records the results, and works out which files the new gain tags change.
func (e *Executor) measure(ctx context.Context, p *AlbumPlan, staged map[*TrackPlan]string) error {
	files := make([]string, len(p.Tracks))
	for i, t := range p.Tracks {
		if s, ok := staged[t]; ok {
			files[i] = s
			continue
		}
		abs, err := e.root().Abs(t.From)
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
			if err := q.PutMirrorGain(ctx, dbq.PutMirrorGainParams{
				Mirror: e.Planner.Mirror.Name, TrackID: p.Tracks[i].Track.ID, SettingsKey: rsgain.SettingsKey,
				AlbumKey: p.AlbumKey, TrackGain: r.TrackGain, TrackPeak: r.TrackPeak,
				AlbumGain: r.AlbumGain, AlbumPeak: r.AlbumPeak, MeasuredAt: now,
			}); err != nil {
				return fmt.Errorf("record gain: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	crash.Point(crash.OutputMeasured)
	p.Measure = false
	for i, t := range p.Tracks {
		t.Tags = withGain(t.Tags, results[i])
		if !t.Encode && t.Row != nil {
			t.Retag = t.Retag || t.Row.Art != e.Planner.embedKey(p) || !sameTags(decodeTags(t.Row.Tags), t.Tags)
		}
	}
	return nil
}

// write tags and verifies a staged file, then puts it in place.
func (e *Executor) write(ctx context.Context, p *AlbumPlan, t *TrackPlan, staged string, front []byte) error {
	if err := tags.Write(staged, t.Tags, front); err != nil {
		return err
	}
	frames, err := e.verify(staged, t.Tags, front, "")
	if err != nil {
		return fmt.Errorf("written file failed verification: %w", err)
	}
	return e.place(ctx, p, t, staged, t.Key.String(), frames)
}

// retag rewrites an existing file's tags and art through a staged copy,
// keeping its audio exactly.
func (e *Executor) retag(ctx context.Context, stage string, i int, p *AlbumPlan, t *TrackPlan, front []byte) error {
	abs, err := e.root().Abs(t.From)
	if err != nil {
		return err
	}
	staged := filepath.Join(stage, fmt.Sprintf("%03d-retag%s", i, e.Planner.Mirror.Ext()))
	if err := fsafe.Copy(abs, staged); err != nil {
		return err
	}
	frames, err := e.Planner.frames(staged)
	if err != nil {
		return err
	}
	if frames != t.Row.Frames {
		return errors.New("its audio differs from what was written; run mirror again to re-encode it")
	}
	if err := tags.Write(staged, t.Tags, front); err != nil {
		return err
	}
	if _, err := e.verify(staged, t.Tags, front, frames); err != nil {
		return fmt.Errorf("retagged file failed verification: %w", err)
	}
	return e.place(ctx, p, t, staged, t.Row.Key, frames)
}

// verify reads a staged file back: its tags must equal want, its only
// picture must be front (or none), and its audio must be frames when
// given. It returns the file's audio identity.
func (e *Executor) verify(staged string, want map[string][]string, front []byte, frames string) (string, error) {
	back, err := tags.Read(staged)
	if err != nil {
		return "", err
	}
	if !sameTags(back.Tags, want) {
		return "", errors.New("tags read back differ")
	}
	if !slices.Equal(back.Front, front) || len(back.Images) != min(len(front), 1) {
		return "", errors.New("embedded art read back differs")
	}
	got, err := e.Planner.frames(staged)
	if err != nil {
		return "", err
	}
	if frames != "" && got != frames {
		return "", errors.New("audio changed while tagging")
	}
	return got, nil
}

// place records a verified staged file at its target, then renames it
// there: over the track's existing file, or at its new path without
// replacing anything. A crash after the record and before the rename
// leaves a file that does not match it, which the next run rewrites.
func (e *Executor) place(ctx context.Context, p *AlbumPlan, t *TrackPlan, staged, key, frames string) error {
	target := t.From
	if target == "" {
		target = t.To
	}
	hash, size, err := fsafe.Hash(staged)
	if err != nil {
		return err
	}
	row := dbq.MirrorFile{
		Mirror: e.Planner.Mirror.Name, Kind: Audio, TrackID: sql.NullInt64{Int64: t.Track.ID, Valid: true},
		Path: target, Key: key, Tags: encodeTags(t.Tags), Art: e.Planner.embedKey(p),
		Hash: hash, Frames: frames, Size: size,
	}
	if err := e.publish(ctx, &t.Row, row, staged, t.From != ""); err != nil {
		return err
	}
	t.From = target
	return nil
}

// publish writes row ahead of renaming staged to its path, then records
// the file's stat. replace says the path holds this mirror's own file.
func (e *Executor) publish(ctx context.Context, rowp **dbq.MirrorFile, row dbq.MirrorFile, staged string, replace bool) error {
	abs, err := e.root().Abs(row.Path)
	if err != nil {
		return err
	}
	if old := *rowp; old != nil {
		row.ID = old.ID
		err = e.DB.Q.UpdateMirrorFile(ctx, dbq.UpdateMirrorFileParams{
			Path: row.Path, Key: row.Key, Tags: row.Tags, Art: row.Art, Hash: row.Hash,
			Frames: row.Frames, Size: row.Size, ID: row.ID,
		})
	} else {
		row.ID, err = e.DB.Q.PutMirrorFile(ctx, dbq.PutMirrorFileParams{
			Mirror: row.Mirror, Kind: row.Kind, TrackID: row.TrackID, AlbumID: row.AlbumID, Path: row.Path,
			Key: row.Key, Tags: row.Tags, Art: row.Art, Hash: row.Hash, Frames: row.Frames, Size: row.Size,
		})
	}
	if err != nil {
		return fmt.Errorf("record: %w", err)
	}
	*rowp = &row
	if err := e.root().MkdirAll(path.Dir(row.Path)); err != nil {
		return err
	}
	if replace {
		err = os.Rename(staged, abs)
	} else {
		err = fsafe.Publish(staged, abs)
	}
	if err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	crash.Point(crash.OutputPublished)
	e.Done++
	return e.record(ctx, &row, row.Path)
}

// move renames a file to its new path without replacing anything, then
// records it. A file already at to is only recorded.
func (e *Executor) move(ctx context.Context, row *dbq.MirrorFile, from, to, point string) error {
	if from == to {
		if row.Path == to {
			return nil
		}
		return e.record(ctx, row, to)
	}
	fromAbs, err := e.root().Abs(from)
	if err != nil {
		return err
	}
	toAbs, err := e.root().Abs(to)
	if err != nil {
		return err
	}
	if err := e.root().MkdirAll(path.Dir(to)); err != nil {
		return err
	}
	if err := fsafe.Publish(fromAbs, toAbs); err != nil {
		return fmt.Errorf("move from %s: %w", from, err)
	}
	crash.Point(point)
	if err := e.record(ctx, row, to); err != nil {
		return err
	}
	return e.root().RemoveEmptyDirs(dirOf(from))
}

// record stores a file's path and stat.
func (e *Executor) record(ctx context.Context, row *dbq.MirrorFile, rel string) error {
	abs, err := e.root().Abs(rel)
	if err != nil {
		return err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	row.Path, row.Mtime = rel, info.ModTime().UnixNano()
	return e.DB.Q.UpdateMirrorFilePath(ctx, dbq.UpdateMirrorFilePathParams{Path: rel, Mtime: row.Mtime, ID: row.ID})
}

// cover writes or moves the album's cover.jpg.
func (e *Executor) cover(ctx context.Context, stage string, p *AlbumPlan, c *CoverPlan) error {
	if c.Write {
		data, err := e.Planner.Art(p)
		if err != nil {
			return err
		}
		staged := filepath.Join(stage, CoverName)
		if err := fsafe.WriteFile(staged, data); err != nil {
			return err
		}
		target := c.From
		if target == "" {
			target = c.To
		}
		row := dbq.MirrorFile{
			Mirror: e.Planner.Mirror.Name, Kind: Cover, AlbumID: sql.NullInt64{Int64: p.Album.ID, Valid: true},
			Path: target, Key: p.ArtKey, Hash: fsafe.HashBytes(data), Size: int64(len(data)),
		}
		if err := e.publish(ctx, &c.Row, row, staged, c.From != ""); err != nil {
			return err
		}
		c.From = target
	}
	if c.Record && !c.Write && !c.Move() {
		return e.record(ctx, c.Row, c.From)
	}
	return nil
}
