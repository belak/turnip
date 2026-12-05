package mirror

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/lame"
	"github.com/belak/turnip/internal/mp3"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/tags"
)

// Executor applies mirror plans.
type Executor struct {
	Settings Settings
	FLAC     flac.Helper
	LAME     lame.Helper
	// Progress, when set, hears each step and each file.
	Progress retag.Progress
	// Jobs is how many files are encoded at once; 0 is one per CPU.
	Jobs int
	// Done, when set, hears each plan once all of it is applied. It is
	// called from the goroutine that called Apply.
	Done func(p *Plan)
}

// Result counts what Apply did, and why the albums it could not finish
// failed.
type Result struct {
	Removed, Moved, Written, Covers, Pruned, Copied, Encoded int
	Failed                                                   []error
}

// albumState tracks one plan through the steps.
type albumState struct {
	p        *Plan
	err      error
	encoding int
}

// Apply applies the plans, each step across every album before the next:
// removing, moving, retagging, the cover files, removing directories
// whose album is gone, and encoding, several files at once. An album that
// fails is left out of the steps after; the others go on, and the
// failures are in the result. Cancelling ctx stops the work under way and
// returns retag.ErrInterrupted: every file written by then is complete,
// and the next sync finishes the rest.
func (e *Executor) Apply(ctx context.Context, plans []*Plan) (Result, error) {
	var res Result
	var albums []*albumState
	for _, p := range plans {
		if len(p.Errors) == 0 && p.Changes() {
			albums = append(albums, &albumState{p: p, encoding: len(p.Encode)})
		}
	}
	fail := func(a *albumState, err error) {
		if a.err == nil {
			a.err = err
			res.Failed = append(res.Failed, fmt.Errorf("%s: %w", a.p.Rel, err))
		}
	}
	for _, a := range albums {
		if err := e.prepare(a.p); err != nil {
			fail(a, err)
		}
	}

	// Each step acts on an album's items one at a time, or on all of them
	// at once.
	type step struct {
		phase string
		items func(p *Plan) []string
		one   func(ctx context.Context, p *Plan, i int) error
		all   func(p *Plan) error
		done  *int
	}
	steps := []step{
		{phase: "remove", items: func(p *Plan) []string { return names(p.Remove, func(r Remove) string { return r.Name }) }, one: e.remove, done: &res.Removed},
		{phase: "move", items: func(p *Plan) []string { return names(p.Moves, func(m Move) string { return m.To }) }, all: e.move, done: &res.Moved},
		{phase: "write", items: func(p *Plan) []string { return names(p.Edits, func(e retag.Edit) string { return e.Name }) }, one: e.write, done: &res.Written},
		{phase: "cover", items: func(p *Plan) []string {
			if p.Cover == nil {
				return nil
			}
			return []string{CoverName}
		}, one: e.cover, done: &res.Covers},
	}
	for _, st := range steps {
		n := 0
		for _, a := range albums {
			if a.err == nil {
				n += len(st.items(a.p))
			}
		}
		if n == 0 {
			continue
		}
		e.step(st.phase, retag.Files(n), n)
		for _, a := range albums {
			items := st.items(a.p)
			if a.err != nil || len(items) == 0 {
				continue
			}
			if ctx.Err() != nil {
				return res, retag.ErrInterrupted
			}
			if st.all != nil {
				for _, it := range items {
					e.item(path.Join(a.p.Rel, it))
				}
				if err := st.all(a.p); err != nil {
					fail(a, err)
					continue
				}
				*st.done += len(items)
				continue
			}
			for i, it := range items {
				e.item(path.Join(a.p.Rel, it))
				if err := st.one(ctx, a.p, i); err != nil {
					fail(a, err)
					break
				}
				*st.done++
			}
		}
	}
	if ctx.Err() != nil {
		return res, retag.ErrInterrupted
	}

	var prune []*albumState
	for _, a := range albums {
		if a.err == nil && a.p.Prune {
			prune = append(prune, a)
		}
	}
	if len(prune) > 0 {
		e.step("cleanup", plural(len(prune), "directory", "directories"), len(prune))
		for _, a := range prune {
			e.item(a.p.Rel + "/")
			if err := e.prune(a.p.Dir); err != nil {
				fail(a, err)
				continue
			}
			res.Pruned++
		}
	}
	for _, a := range albums {
		if a.err == nil && a.encoding == 0 && e.Done != nil {
			e.Done(a.p)
		}
	}

	for _, copies := range []bool{true, false} {
		if err := e.encodeAll(ctx, albums, &res, copies); err != nil {
			return res, err
		}
	}
	return res, nil
}

func names[T any](items []T, name func(T) string) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = name(it)
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func (e *Executor) step(phase, detail string, items int) {
	if e.Progress != nil {
		e.Progress.Step(phase, detail, items)
	}
}

func (e *Executor) item(name string) {
	if e.Progress != nil {
		e.Progress.Item(name)
	}
}

// prepare creates the album directory for a plan that writes into it, and
// clears staging a crash left there.
func (e *Executor) prepare(p *Plan) error {
	if len(p.Moves)+len(p.Encode) > 0 || p.Cover != nil {
		if err := os.MkdirAll(p.Dir, 0o755); err != nil {
			return err
		}
	}
	if _, err := os.Stat(p.Dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return retag.ClearStaging(p.Dir)
}

// unchanged refuses a file whose stat differs from the plan's.
func unchanged(path string, want Stat) error {
	got, err := stat(path)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s: %w", path, retag.ErrChanged)
	}
	return nil
}

func (e *Executor) remove(_ context.Context, p *Plan, i int) error {
	r := p.Remove[i]
	full := filepath.Join(p.Dir, r.Name)
	if err := unchanged(full, r.Stat); err != nil {
		return err
	}
	return os.Remove(full)
}

// move renames the plan's files through a staging directory, so a file
// can take a name another is leaving.
func (e *Executor) move(p *Plan) error {
	stage, err := retag.NewStage(p.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	staged := make([]string, len(p.Moves))
	for i, m := range p.Moves {
		if err := unchanged(m.From, m.Stat); err != nil {
			return err
		}
		staged[i] = filepath.Join(stage, fmt.Sprintf("%d%s", i, Ext))
		if err := os.Rename(m.From, staged[i]); err != nil {
			return fmt.Errorf("move %s: %w", m.From, err)
		}
	}
	for i, m := range p.Moves {
		if err := fsafe.Publish(staged[i], filepath.Join(p.Dir, m.To)); err != nil {
			return fmt.Errorf("move to %s: %w", m.To, err)
		}
		crash.Point(crash.PathRenamed)
	}
	return nil
}

// write retags one mirror file, verified by its audio frames.
func (e *Executor) write(ctx context.Context, p *Plan, i int) error {
	edit := p.Edits[i]
	id, err := mp3.FrameHash(filepath.Join(p.Dir, edit.Name))
	if err != nil {
		return err
	}
	edit.AudioID = id
	w := &retag.Writer{FLAC: e.FLAC}
	_, err = w.Apply(ctx, p.Dir, []retag.Edit{edit})
	return err
}

// cover writes cover.jpg through a temporary file renamed over it.
func (e *Executor) cover(_ context.Context, p *Plan, _ int) error {
	stage, err := retag.NewStage(p.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	tmp := filepath.Join(stage, CoverName)
	if err := fsafe.WriteFile(tmp, p.Cover.Data); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(p.Dir, CoverName))
}

// prune removes a directory whose album is gone, then each parent it
// leaves empty, up to the mirror root. A directory that is not empty is
// left.
func (e *Executor) prune(dir string) error {
	root := filepath.Clean(e.Settings.Root)
	for d := filepath.Clean(dir); d != root && strings.HasPrefix(d, root+string(filepath.Separator)); d = filepath.Dir(d) {
		entries, err := os.ReadDir(d)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return nil
		}
		if err := os.Remove(d); err != nil {
			return err
		}
	}
	return nil
}

// encodeAll encodes every album's files, or with copies set copies its
// lossy ones, e.Jobs at a time, calling Done for each album as its last
// file is in place. When ctx is cancelled the failures are not reported:
// on a terminal, ^C reaches flac and lame too, which can fail before the
// cancel is seen.
func (e *Executor) encodeAll(ctx context.Context, albums []*albumState, res *Result, copies bool) error {
	type task struct {
		a *albumState
		j Job
	}
	var todo []task
	for _, a := range albums {
		if a.err != nil {
			continue
		}
		for _, j := range a.p.Encode {
			if j.Copy == copies {
				todo = append(todo, task{a, j})
			}
		}
	}
	if len(todo) == 0 {
		return nil
	}
	jobs := e.Jobs
	if jobs <= 0 {
		jobs = runtime.NumCPU()
	}
	phase, done := "encode", &res.Encoded
	if copies {
		phase, done = "copy", &res.Copied
	}
	e.step(phase, retag.Files(len(todo)), len(todo))

	type result struct {
		a   *albumState
		err error
	}
	var mu sync.Mutex
	failed := func(a *albumState) bool {
		mu.Lock()
		defer mu.Unlock()
		return a.err != nil
	}
	tasks := make(chan task)
	results := make(chan result)
	var wg sync.WaitGroup
	for range jobs {
		wg.Go(func() {
			for t := range tasks {
				results <- result{t.a, e.encode(ctx, t.a.p, t.j)}
			}
		})
	}
	go func() {
		defer close(results)
		defer wg.Wait()
		defer close(tasks)
		for _, t := range todo {
			if ctx.Err() != nil {
				return
			}
			if failed(t.a) {
				results <- result{t.a, errSkipped}
				continue
			}
			select {
			case tasks <- t:
				e.item(path.Join(t.a.p.Rel, t.j.To))
			case <-ctx.Done():
				return
			}
		}
	}()
	var failures []error
	for r := range results {
		mu.Lock()
		r.a.encoding--
		switch {
		case r.err == nil:
			*done++
		case r.err != errSkipped && r.a.err == nil:
			r.a.err = r.err
			failures = append(failures, fmt.Errorf("%s: %w", r.a.p.Rel, r.err))
		}
		done := r.a.err == nil && r.a.encoding == 0 && ctx.Err() == nil
		mu.Unlock()
		if done && e.Done != nil {
			e.Done(r.a.p)
		}
	}
	if ctx.Err() != nil {
		return retag.ErrInterrupted
	}
	res.Failed = append(res.Failed, failures...)
	return nil
}

// errSkipped marks a file not encoded because its album already failed.
var errSkipped = errors.New("skipped")

// encode encodes one file into staging, or copies a lossy one, writes
// its tags and cover, verifies it, and publishes it.
func (e *Executor) encode(ctx context.Context, p *Plan, j Job) error {
	src := filepath.Join(p.Source, j.Source)
	if err := unchanged(src, j.SourceStat); err != nil {
		return err
	}
	if j.Copy {
		return e.copy(p, j, src)
	}
	info, err := flac.ReadStreamInfo(src)
	if err != nil {
		return err
	}
	format := lame.Format{SampleRate: info.SampleRate, BitDepth: info.BitDepth, Channels: info.Channels}
	stage, err := retag.NewStage(p.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	staged := filepath.Join(stage, j.To)

	if err := e.pipe(ctx, src, format, staged); err != nil {
		return fmt.Errorf("%s: %w", j.Source, err)
	}
	if err := tags.Update(staged, j.Change); err != nil {
		return err
	}
	if err := e.verify(ctx, staged, j, info); err != nil {
		return fmt.Errorf("%s: encoded file failed verification: %w", j.To, err)
	}

	return e.publish(p, j, staged)
}

// copy copies a lossy file into staging, writes its tags and cover, and
// checks its audio frames are the source's before publishing it.
func (e *Executor) copy(p *Plan, j Job, src string) error {
	stage, err := retag.NewStage(p.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	staged := filepath.Join(stage, j.To)
	if err := fsafe.Copy(src, staged); err != nil {
		return err
	}
	if err := tags.Update(staged, j.Change); err != nil {
		return err
	}
	if err := mp3.Verify(staged, j.AudioID); err != nil {
		return fmt.Errorf("%s: copy failed verification: %w", j.To, err)
	}
	if err := verifyTags(staged, j); err != nil {
		return fmt.Errorf("%s: copy failed verification: %w", j.To, err)
	}
	return e.publish(p, j, staged)
}

// publish moves a verified file into the mirror: over the file it
// replaces, or to a free name.
func (e *Executor) publish(p *Plan, j Job, staged string) error {
	dst := filepath.Join(p.Dir, j.To)
	if j.Replace {
		if err := unchanged(dst, j.ReplaceStat); err != nil {
			return err
		}
		if err := os.Rename(staged, dst); err != nil {
			return fmt.Errorf("publish: %w", err)
		}
	} else if err := fsafe.Publish(staged, dst); err != nil {
		return fmt.Errorf("publish %s: %w", j.To, err)
	}
	crash.Point(crash.Encoded)
	return nil
}

// pipe decodes src with flac into lame, which writes dst.
func (e *Executor) pipe(ctx context.Context, src string, f lame.Format, dst string) error {
	pr, pw := io.Pipe()
	decoded := make(chan error, 1)
	go func() {
		err := e.FLAC.Decode(ctx, src, pw)
		pw.CloseWithError(err)
		decoded <- err
	}()
	encErr := e.LAME.Encode(ctx, pr, f, e.Settings.LAME, dst)
	// Unblock flac if lame stopped reading.
	_ = pr.CloseWithError(io.ErrClosedPipe)
	decErr := <-decoded
	if decErr != nil && !errors.Is(decErr, io.ErrClosedPipe) {
		return decErr
	}
	return encErr
}

// verifyTags checks a written file's tags and cover read back as the job
// wrote them.
func verifyTags(path string, j Job) error {
	got, err := tags.Read(path)
	if err != nil {
		return err
	}
	if !tags.SameTags(got.Tags, j.Change.Apply(nil)) {
		return errors.New("tags read back differ")
	}
	if j.Change.Front == nil && len(got.Images) > 0 ||
		j.Change.Front != nil && (len(got.Images) != 1 || got.Images[0].Type != tags.FrontCoverType || !bytes.Equal(got.Front, j.Change.Front.Data)) {
		return errors.New("cover read back differs")
	}
	return nil
}

// verify checks an encoded file: its tags and cover read back as written,
// its channels are the source's, and it decodes to the source's length at
// its own sample rate.
func (e *Executor) verify(ctx context.Context, path string, j Job, src flac.StreamInfo) error {
	if err := verifyTags(path, j); err != nil {
		return err
	}
	got, err := tags.Read(path)
	if err != nil {
		return err
	}
	if got.Audio.Channels != src.Channels {
		return fmt.Errorf("%d channels, not the source's %d", got.Audio.Channels, src.Channels)
	}
	if src.Samples == 0 || src.SampleRate == 0 {
		return nil
	}
	n, err := e.LAME.Samples(ctx, path, got.Audio.Channels)
	if err != nil {
		return err
	}
	rate := int64(got.Audio.SampleRate)
	want := src.Samples * rate / int64(src.SampleRate)
	if tolerance := max(2, rate/1000); n < want-tolerance || n > want+tolerance {
		return fmt.Errorf("decodes to %d sample frames, not the source's %d", n, want)
	}
	return nil
}
