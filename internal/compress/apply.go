package compress

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/tags"
)

// Executor applies compress plans.
type Executor struct {
	FLAC  flac.Helper
	Cache cache.Cache
	// Progress, when set, hears the step and each file.
	Progress retag.Progress
	// Jobs is how many files are encoded at once; 0 is one per CPU.
	Jobs int
}

// Result counts what Apply did: the files encoded, those replaced, and
// how many bytes smaller their audio is.
type Result struct {
	Checked, Replaced int
	Saved             int64
}

// Apply encodes each file of the plan again into staging, verifies the
// copy's audio, tags, and pictures, and renames it over the file when its
// audio is smaller, recording the size the file settled on either way.
// The first failure stops the files not yet started. Cancelling ctx
// stops the work under way and returns retag.ErrInterrupted: every file
// replaced by then is complete.
func (e *Executor) Apply(ctx context.Context, p *Plan) (Result, error) {
	var res Result
	if len(p.Jobs) == 0 {
		return res, nil
	}
	if err := retag.ClearStaging(p.Dir); err != nil {
		return res, err
	}
	jobs := e.Jobs
	if jobs <= 0 {
		jobs = runtime.NumCPU()
	}
	if e.Progress != nil {
		e.Progress.Step("compress", retag.Files(len(p.Jobs))+" with "+Settings(p.Args), len(p.Jobs))
	}

	type result struct {
		saved int64
		err   error
	}
	work, stop := context.WithCancel(ctx)
	defer stop()
	tasks := make(chan Job)
	results := make(chan result)
	var wg sync.WaitGroup
	for range jobs {
		wg.Go(func() {
			for j := range tasks {
				saved, err := e.encode(work, p, j)
				results <- result{saved, err}
			}
		})
	}
	go func() {
		defer close(results)
		defer wg.Wait()
		defer close(tasks)
		for _, j := range p.Jobs {
			select {
			case tasks <- j:
				if e.Progress != nil {
					e.Progress.Item(j.Name)
				}
			case <-work.Done():
				return
			}
		}
	}()
	var errs []error
	for r := range results {
		switch {
		case r.err != nil:
			errs = append(errs, r.err)
			stop()
		case r.saved > 0:
			res.Checked++
			res.Replaced++
			res.Saved += r.saved
		default:
			res.Checked++
		}
	}
	if ctx.Err() != nil {
		return res, retag.ErrInterrupted
	}
	// Files cut short by the first failure fail with it; report that one.
	for _, err := range errs {
		if !errors.Is(err, context.Canceled) {
			return res, err
		}
	}
	if len(errs) > 0 {
		return res, errs[0]
	}
	return res, nil
}

// encode encodes one file again and returns how many bytes smaller its
// audio is, 0 when it is left as it was.
func (e *Executor) encode(ctx context.Context, p *Plan, j Job) (int64, error) {
	path := filepath.Join(p.Dir, j.Name)
	if err := unchanged(path, j); err != nil {
		return 0, err
	}
	before, err := tags.Read(path)
	if err != nil {
		return 0, err
	}
	stage, err := retag.NewStage(p.Dir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	staged := filepath.Join(stage, filepath.Base(j.Name))
	if err := e.FLAC.Encode(ctx, path, staged, p.Args); err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, fmt.Errorf("%s: %w", path, err)
	}
	if err := e.verify(ctx, staged, j, before); err != nil {
		return 0, fmt.Errorf("%s: encoded copy failed verification: %w", path, err)
	}
	size, err := audioSize(staged)
	if err != nil {
		return 0, err
	}

	settled, saved := j.AudioSize, int64(0)
	if size < j.AudioSize {
		if err := unchanged(path, j); err != nil {
			return 0, err
		}
		if err := os.Rename(staged, path); err != nil {
			return 0, fmt.Errorf("publish %s: %w", path, err)
		}
		crash.Point(crash.ContentRenamed)
		settled, saved = size, j.AudioSize-size
	}
	entry := Entry{Settings: Settings(p.Args), AudioSize: settled}
	if err := e.Cache.PutJSON(Path(Key(j.AudioID, p.Args)), entry); err != nil {
		return saved, err
	}
	return saved, nil
}

// verify checks an encoded copy: flac -t passes, its audio identity is the
// file's, and its tags and pictures read back as the file's.
func (e *Executor) verify(ctx context.Context, staged string, j Job, before *tags.File) error {
	if err := e.FLAC.Verify(ctx, staged, j.AudioID); err != nil {
		return err
	}
	after, err := tags.Read(staged)
	if err != nil {
		return err
	}
	if !tags.SameTags(before.Tags, after.Tags) {
		return errors.New("tags read back differ")
	}
	if !slices.Equal(before.Images, after.Images) || !bytes.Equal(before.Front, after.Front) {
		return errors.New("pictures read back differ")
	}
	return nil
}

func unchanged(path string, j Job) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != j.Size || info.ModTime().UnixNano() != j.ModTime {
		return fmt.Errorf("%s: %w", path, retag.ErrChanged)
	}
	return nil
}
