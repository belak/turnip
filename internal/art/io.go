package art

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/retag"
)

// IsCoverFile reports whether a file in the album directory is the cover
// file: cover.jpg or cover.png, in any case.
func IsCoverFile(name string) bool {
	name = strings.ToLower(name)
	return name == CoverStem+Ext(JPEG) || name == CoverStem+Ext(PNG)
}

// ReadLocal reads the album directory's cover files and the other images
// named in the policy's cover names.
func ReadLocal(a *inspect.Album, p Policy) (covers, named []Image, err error) {
	for _, rel := range a.Other {
		if strings.Contains(rel, "/") || !IsImageName(rel) {
			continue
		}
		stem := strings.TrimSuffix(rel, filepath.Ext(rel))
		isCover := IsCoverFile(rel)
		isNamed := false
		for _, n := range p.Names {
			isNamed = isNamed || strings.EqualFold(stem, n)
		}
		if !isCover && !isNamed {
			continue
		}
		data, err := os.ReadFile(filepath.Join(a.Dir, rel))
		if err != nil {
			return nil, nil, err
		}
		img := Image{Name: rel, From: rel, Data: data}
		if isCover {
			covers = append(covers, img)
		} else {
			named = append(named, img)
		}
	}
	return covers, named, nil
}

// Load reads what Make needs into in: the cover files and named images in
// the album directory, and the Cover Art Archive's front when NeedsRemote
// says so. A failed Cover Art Archive request is not an error: Make
// warns and chooses from the local images.
func Load(ctx context.Context, c cache.Cache, src CoverArt, in Input) (Input, error) {
	var err error
	if in.Covers, in.Named, err = ReadLocal(in.Album, in.Policy); err != nil {
		return in, err
	}
	if NeedsRemote(in) {
		r := Remote{Cache: c, Source: src}
		if in.Remote, err = r.Front(ctx, in.Release, in.Refresh); err != nil {
			in.RemoteErr = err.Error()
		}
	}
	return in, nil
}

// CoverArt lists and fetches Cover Art Archive images.
type CoverArt interface {
	CoverArtIndex(ctx context.Context, id string) ([]mb.CoverImage, []byte, error)
	CoverArtImage(ctx context.Context, url string) ([]byte, error)
}

// Remote reads Cover Art Archive fronts through the cache: the listing at
// art/<release>/index.json and each image at art/<release>/<id><ext>.
type Remote struct {
	Cache  cache.Cache
	Source CoverArt
}

// Front returns a release's front cover, or nil when it has none. A
// listing in the cache is used unless refresh is set.
func (r Remote) Front(ctx context.Context, release string, refresh bool) (*Image, error) {
	indexPath := filepath.Join("art", release, "index.json")
	raw, err := r.Cache.Get(indexPath)
	if err != nil {
		return nil, err
	}
	var images []mb.CoverImage
	if raw != nil && !refresh {
		images, err = mb.DecodeCoverArt(raw)
	}
	if raw == nil || refresh || err != nil {
		if images, raw, err = r.Source.CoverArtIndex(ctx, release); err != nil {
			return nil, err
		}
		if err := r.Cache.Put(indexPath, raw); err != nil {
			return nil, err
		}
	}
	front, ok := mb.Front(images)
	if !ok {
		return nil, nil
	}
	imgPath := filepath.Join("art", release, string(front.ID)+front.Ext())
	data, err := r.Cache.Get(imgPath)
	if err != nil {
		return nil, err
	}
	if data == nil {
		if data, err = r.Source.CoverArtImage(ctx, front.Image); err != nil {
			return nil, err
		}
		if err := r.Cache.Put(imgPath, data); err != nil {
			return nil, err
		}
	}
	return &Image{From: "the Cover Art Archive", Data: data}, nil
}

// WriteCover writes a plan's cover file: a temporary file in the album
// directory, then a rename. A new cover never replaces a file; a refresh
// replaces the cover it chose again and removes one of the other format.
func WriteCover(p *Plan) error {
	if p.Cover == nil {
		return nil
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	tmp := filepath.Join(p.Dir, inspect.TempPrefix+"cover-"+hex.EncodeToString(b[:]))
	if err := fsafe.WriteFile(tmp, p.Cover.Data); err != nil {
		return fmt.Errorf("write %s: %w", p.Cover.Name, err)
	}
	dst := filepath.Join(p.Dir, p.Cover.Name)
	exists, err := fsafe.Exists(dst)
	if err == nil && exists {
		err = os.Rename(tmp, dst)
	} else if err == nil {
		err = fsafe.Publish(tmp, dst)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", p.Cover.Name, err)
	}
	if p.Remove != "" {
		if err := os.Remove(filepath.Join(p.Dir, p.Remove)); err != nil {
			return err
		}
	}
	return nil
}

// Executor applies art plans.
type Executor struct {
	Writer *retag.Writer
}

// Apply writes a plan's cover file, then the pictures. It returns how
// many audio files it wrote.
func (e *Executor) Apply(ctx context.Context, p *Plan) (int, error) {
	if len(p.Errors) > 0 {
		return 0, fmt.Errorf("%s", strings.Join(p.Errors, "; "))
	}
	if p.Cover != nil {
		e.Writer.Report("writing %s", p.Cover.Name)
	}
	if err := WriteCover(p); err != nil {
		return 0, err
	}
	return e.Writer.Apply(ctx, p.Dir, p.Edits)
}
