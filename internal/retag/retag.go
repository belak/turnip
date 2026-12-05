// Package retag applies selective writes to an album's audio files. Each
// file is copied to a staging directory inside the album directory,
// written, verified, and renamed over the original, so a crash leaves
// either the old file or the new one.
package retag

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/mp3"
	"github.com/belak/turnip/internal/tags"
)

// ErrInterrupted reports that the context was cancelled between files.
// The files written so far are complete; the next run finishes the rest.
var ErrInterrupted = errors.New("interrupted")

// ErrChanged refuses a file that changed after it was read for the plan.
var ErrChanged = errors.New("changed since it was read; run the command again to review it")

// Edit is one file's write.
type Edit struct {
	// Name is the file name in the album directory.
	Name string
	// AudioID is the file's audio identity, which the written copy must
	// keep: the FLAC one (see flac.Helper.AudioIdentity), or for an MP3
	// its frame hash (see mp3.FrameHash).
	AudioID string
	// Size and ModTime are the file's stat when read; a file that differs
	// is refused.
	Size    int64
	ModTime int64
	Change  tags.Change
}

// For returns an edit of an album file with its identity and stat filled
// in.
func For(f inspect.File, c tags.Change) Edit {
	return Edit{Name: f.Name, AudioID: f.AudioID, Size: f.Size, ModTime: f.ModTime, Change: c}
}

// Merge combines edit sets into one write per file, in the order files
// first appear. Two sets writing the same family of one file is an error.
func Merge(sets ...[]Edit) ([]Edit, error) {
	var out []Edit
	at := map[string]int{}
	for _, set := range sets {
		for _, e := range set {
			i, ok := at[e.Name]
			if !ok {
				at[e.Name] = len(out)
				out = append(out, e)
				continue
			}
			c, err := tags.Merge(out[i].Change, e.Change)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", e.Name, err)
			}
			out[i].Change = c
		}
	}
	return out, nil
}

// Progress hears what an apply does: each step as it starts, with its
// phase (one lowercase word, such as "write"), a detail such as "13
// files", and how many items it has (0 for a step without), then each
// item as it starts.
type Progress interface {
	Step(phase, detail string, items int)
	Item(name string)
}

// Writer applies edits.
type Writer struct {
	FLAC flac.Helper
	// Progress, when set, hears the write step and each file.
	Progress Progress
	// InPlace writes each file where it is, verified but without a staged
	// copy to rename over it. It is for an album that is itself a
	// disposable copy, such as import's staging: a crash there loses
	// nothing, since the next run copies the rip again.
	InPlace bool
}

// Step tells Progress a step starts, if it is set. The executors that
// write through w report their other steps here too; a nil w reports
// nothing.
func (w *Writer) Step(phase, detail string, items int) {
	if w != nil && w.Progress != nil {
		w.Progress.Step(phase, detail, items)
	}
}

func (w *Writer) item(name string) {
	if w != nil && w.Progress != nil {
		w.Progress.Item(name)
	}
}

// Files counts files for a step's detail: "1 file", "13 files".
func Files(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// Apply writes each edit to its file in dir and returns how many files it
// wrote. Cancelling ctx stops before the next file; the one in flight
// finishes.
func (w *Writer) Apply(ctx context.Context, dir string, edits []Edit) (int, error) {
	if err := ClearStaging(dir); err != nil {
		return 0, err
	}
	var todo []Edit
	for _, e := range edits {
		if !e.Change.Empty() {
			todo = append(todo, e)
		}
	}
	if len(todo) == 0 {
		return 0, nil
	}
	stage := ""
	if !w.InPlace {
		var err error
		if stage, err = NewStage(dir); err != nil {
			return 0, err
		}
		defer func() { _ = os.RemoveAll(stage) }()
	}

	work := context.WithoutCancel(ctx)
	w.Step("write", Files(len(todo)), len(todo))
	for i, e := range todo {
		if ctx.Err() != nil {
			return i, ErrInterrupted
		}
		w.item(e.Name)
		if err := w.write(work, dir, stage, e); err != nil {
			return i, fmt.Errorf("%s: %w", filepath.Join(dir, e.Name), err)
		}
	}
	return len(todo), nil
}

// ClearStaging removes staging directories a crash left in dir.
func ClearStaging(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), inspect.TempPrefix) {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return fmt.Errorf("remove leftover staging: %w", err)
			}
		}
	}
	return nil
}

// NewStage creates a staging directory in dir, which ClearStaging removes
// if a crash leaves it.
func NewStage(dir string) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	stage := filepath.Join(dir, inspect.TempPrefix+hex.EncodeToString(b[:]))
	if err := os.Mkdir(stage, 0o755); err != nil {
		return "", fmt.Errorf("create staging: %w", err)
	}
	return stage, nil
}

func (w *Writer) write(ctx context.Context, dir, stage string, e Edit) error {
	path := filepath.Join(dir, e.Name)
	if err := unchanged(path, e); err != nil {
		return err
	}
	before, err := tags.Read(path)
	if err != nil {
		return err
	}
	staged := path
	if !w.InPlace {
		staged = filepath.Join(stage, e.Name)
		if err := fsafe.Copy(path, staged); err != nil {
			return err
		}
		crash.Point(crash.Staged)
	}
	if err := tags.Update(staged, e.Change); err != nil {
		return err
	}
	if err := w.verify(ctx, staged, e.AudioID); err != nil {
		return fmt.Errorf("staged file failed verification: %w", err)
	}
	after, err := tags.Read(staged)
	if err != nil {
		return err
	}
	if !tags.SameTags(after.Tags, e.Change.Apply(before.Tags)) || !samePictures(before, after, e.Change) {
		return errors.New("staged file failed verification: tags or pictures read back differ")
	}
	if w.InPlace {
		return nil
	}
	if err := unchanged(path, e); err != nil {
		return err
	}
	if err := os.Rename(staged, path); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	crash.Point(crash.ContentRenamed)
	return nil
}

// verify checks a staged file's audio against its identity: an MP3 by its
// frame hash, anything else with flac.
func (w *Writer) verify(ctx context.Context, path, want string) error {
	if strings.EqualFold(filepath.Ext(path), ".mp3") {
		return mp3.Verify(path, want)
	}
	return w.FLAC.Verify(ctx, path, want)
}

func samePictures(before, after *tags.File, c tags.Change) bool {
	if !c.Pictures {
		return slices.Equal(before.Images, after.Images) && bytes.Equal(before.Front, after.Front)
	}
	if c.Front == nil {
		return len(after.Images) == 0
	}
	return len(after.Images) == 1 && after.Images[0].Type == tags.FrontCoverType && bytes.Equal(after.Front, c.Front.Data)
}

func unchanged(path string, e Edit) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != e.Size || info.ModTime().UnixNano() != e.ModTime {
		return ErrChanged
	}
	return nil
}
