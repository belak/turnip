package importer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/glob"
)

// sidecar reports whether a rip's non-audio file is copied with it.
func sidecar(s config.Sidecars, rel string) bool {
	include := s.Include
	if len(include) == 0 {
		include = []string{"**"}
	}
	return glob.Any(include, rel) && !glob.Any(s.Exclude, rel)
}

// chooseCover picks the album's cover: the largest, by pixel count, of the
// rip's cover file, its first embedded front cover, and the release's
// Cover Art Archive front. The rip's images are candidates whatever the
// sidecar filter says. It returns nil when the album keeps the cover file
// it already has, or has no cover at all.
func (im *Importer) chooseCover(ctx context.Context, c *Candidate) (*fix.Cover, error) {
	type option struct {
		data []byte
		from string
		file string
	}
	var opts []option

	entries, err := os.ReadDir(c.Dir)
	if err != nil {
		return nil, err
	}
	var cands []art.Candidate
	data := map[string][]byte{}
	for _, e := range entries {
		rel := e.Name()
		if !e.Type().IsRegular() || !art.IsImageName(rel) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(c.Dir, rel))
		if err != nil {
			return nil, err
		}
		info, err := art.Inspect(b)
		if err != nil {
			continue
		}
		cands = append(cands, art.Candidate{Name: rel, Width: info.Width, Height: info.Height})
		data[rel] = b
	}
	if best, ok := im.Art.Choose(cands); ok {
		opts = append(opts, option{data: data[best.Name], from: best.Name, file: best.Name})
	}
	for _, f := range c.Files.Files {
		if f.Front != nil {
			opts = append(opts, option{data: f.Front, from: "the embedded front cover"})
			break
		}
	}
	if c.Release != nil && im.MB != nil {
		caa, err := im.MB.FrontCover(ctx, c.Release.ID)
		if err != nil {
			return nil, err
		}
		if caa != nil {
			opts = append(opts, option{data: caa, from: "the Cover Art Archive"})
		}
	}

	var best *option
	bestPixels := 0
	for i := range opts {
		info, err := art.Inspect(opts[i].data)
		if err != nil {
			continue
		}
		if px := info.Width * info.Height; px > bestPixels {
			best, bestPixels = &opts[i], px
		}
	}
	if best == nil {
		return nil, nil
	}
	info, _ := art.Inspect(best.data)
	name := art.CoverStem + art.Ext(info.Format)
	if best.file == name && slices.Contains(c.Other, name) {
		// The rip's own cover file is copied with its sidecars.
		return nil, nil
	}
	if c.InPlace() && hasCoverFile(c.Dir) {
		// An in-place import never replaces a file in the master.
		return nil, nil
	}
	return &fix.Cover{Name: name, Data: best.data, From: best.from}, nil
}

// hasCoverFile reports whether dir holds a cover.jpg or cover.png.
func hasCoverFile(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if isCoverName(e.Name()) {
			return true
		}
	}
	return false
}

func isCoverName(name string) bool {
	return art.IsImageName(name) && strings.EqualFold(strings.TrimSuffix(name, filepath.Ext(name)), art.CoverStem)
}

// copy builds the album in staging (its audio, its sidecars, and the
// chosen cover), verifies every audio file, and publishes the directory at
// dir in the master without replacing anything. A directory there that is
// an exact copy of this rip, left by an interrupted import, is taken as
// published.
func (im *Importer) copy(ctx context.Context, c *Candidate, dir string) error {
	dst, err := im.Master.Abs(dir)
	if err != nil {
		return err
	}
	if ok, err := fsafe.Exists(dst); err != nil {
		return err
	} else if ok {
		return im.checkEarlierCopy(ctx, c, dir)
	}

	stage, err := im.Master.Stage()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	album := filepath.Join(stage, "album")
	for i, f := range c.Files.Files {
		to := filepath.Join(album, filepath.Base(f.Path))
		if err := os.MkdirAll(album, 0o755); err != nil {
			return err
		}
		if err := fsafe.Copy(f.Path, to); err != nil {
			return err
		}
		if err := flac.Verify(ctx, to, c.Audio[i]); err != nil {
			return fmt.Errorf("copy of %s failed verification: %w", f.Path, err)
		}
	}
	for _, rel := range c.Other {
		if c.Plan.Cover != nil && isCoverName(rel) {
			continue
		}
		from := filepath.Join(c.Dir, filepath.FromSlash(rel))
		to := filepath.Join(album, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := fsafe.Copy(from, to); err != nil {
			return err
		}
		want, _, err := fsafe.Hash(from)
		if err != nil {
			return err
		}
		if got, _, err := fsafe.Hash(to); err != nil || got != want {
			return fmt.Errorf("copy of %s failed verification", from)
		}
	}
	if cv := c.Plan.Cover; cv != nil {
		if err := fsafe.WriteFile(filepath.Join(album, cv.Name), cv.Data); err != nil {
			return err
		}
	}
	crash.Point(crash.ImportStaged)

	if err := im.Master.MkdirAll(filepath.Dir(dir)); err != nil {
		return err
	}
	if err := fsafe.PublishDir(album, dst); err != nil {
		if errors.Is(err, fsafe.ErrExists) {
			return fmt.Errorf("%s/ already exists", dir)
		}
		return err
	}
	crash.Point(crash.ImportPublished)
	return nil
}

// checkEarlierCopy accepts the existing directory at dir as this rip's
// copy left by an interrupted import: no album records it, and it holds
// exactly the files a copy would place. Otherwise it returns an error,
// listing the files that differ.
func (im *Importer) checkEarlierCopy(ctx context.Context, c *Candidate, dir string) error {
	dst, err := im.Master.Abs(dir)
	if err != nil {
		return err
	}
	albums, err := im.DB.Q.ListAlbums(ctx)
	if err != nil {
		return err
	}
	for _, a := range albums {
		if a.Path == filepath.ToSlash(dir) {
			return fmt.Errorf("%s/ already exists", dir)
		}
	}
	diff, err := copyDiff(ctx, c, dst)
	if err != nil {
		return err
	}
	if len(diff) > 0 {
		return fmt.Errorf("%s/ already exists and differs from this rip: %s", dir, strings.Join(diff, ", "))
	}
	return nil
}

// copyDiff compares dir with the copy of the rip that copy would make,
// listing each file as missing, extra, or different. Audio is compared by
// audio identity, every other file by its bytes.
func copyDiff(ctx context.Context, c *Candidate, dir string) ([]string, error) {
	same := map[string]func(path string) bool{}
	for i, f := range c.Files.Files {
		id := c.Audio[i]
		same[filepath.Base(f.Path)] = func(path string) bool {
			got, err := flac.AudioIdentity(ctx, path)
			return err == nil && got == id
		}
	}
	sameHash := func(want string) func(string) bool {
		return func(path string) bool {
			got, _, err := fsafe.Hash(path)
			return err == nil && got == want
		}
	}
	for _, rel := range c.Other {
		if c.Plan.Cover != nil && isCoverName(rel) {
			continue
		}
		want, _, err := fsafe.Hash(filepath.Join(c.Dir, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		same[rel] = sameHash(want)
	}
	if cv := c.Plan.Cover; cv != nil {
		same[cv.Name] = sameHash(fsafe.HashBytes(cv.Data))
	}

	var diff []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		check, ok := same[rel]
		switch {
		case !ok:
			diff = append(diff, "extra "+rel)
		case !d.Type().IsRegular() || !check(path):
			diff = append(diff, "different "+rel)
		}
		delete(same, rel)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for rel := range same {
		diff = append(diff, "missing "+rel)
	}
	slices.Sort(diff)
	return diff, nil
}

// writeCover adds the chosen cover to an in-place album, never replacing
// a file.
func (im *Importer) writeCover(dir string, cv *fix.Cover) error {
	stage, err := im.Master.Stage()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	staged := filepath.Join(stage, cv.Name)
	if err := fsafe.WriteFile(staged, cv.Data); err != nil {
		return err
	}
	err = fsafe.Publish(staged, filepath.Join(dir, cv.Name))
	if errors.Is(err, fs.ErrExist) || errors.Is(err, fsafe.ErrExists) {
		return nil
	}
	return err
}
