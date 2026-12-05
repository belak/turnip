package mirror

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/art"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/tags"
)

// Load reads what Make plans from besides the library album: the mirror
// album directory, unless in.Dest is set, and the covers.
func Load(in Input) (Input, error) {
	if in.Dest == nil {
		d, err := ReadDest(in.Settings.Root, in.Rel)
		if err != nil {
			return in, err
		}
		in.Dest = d
	}
	if in.Source != nil {
		in.Art, in.Cover, in.ArtErr = images(in.Source, in.Settings)
	}
	return in, nil
}

// ReadDest reads the mirror album directory at rel under root. One that
// does not exist reads as empty.
func ReadDest(root, rel string) (*Dest, error) {
	d := &Dest{Dir: filepath.Join(root, filepath.FromSlash(rel))}
	entries, err := os.ReadDir(d.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", d.Dir, err)
	}
	for _, e := range entries {
		name := e.Name()
		switch {
		case strings.HasPrefix(name, "."), e.IsDir():
			// Hidden files are turnip's staging, NFS's .nfs files, or a
			// desktop's (.DS_Store, ._ files); directories are other
			// albums.
		case name == CoverName && e.Type().IsRegular():
			data, err := os.ReadFile(filepath.Join(d.Dir, name))
			if err != nil {
				return nil, err
			}
			st, err := stat(filepath.Join(d.Dir, name))
			if err != nil {
				return nil, err
			}
			d.Cover, d.CoverStat = Hash(data), st
		case strings.EqualFold(filepath.Ext(name), Ext) && e.Type().IsRegular():
			f, err := readFile(d.Dir, name, path.Join(rel, name))
			if err != nil {
				return nil, err
			}
			d.Files = append(d.Files, f)
		default:
			d.Other = append(d.Other, name)
		}
	}
	return d, nil
}

func readFile(dir, name, rel string) (DestFile, error) {
	full := filepath.Join(dir, name)
	st, err := stat(full)
	if err != nil {
		return DestFile{}, err
	}
	tf, err := tags.Read(full)
	if err != nil {
		return DestFile{}, err
	}
	f := DestFile{Dir: dir, Name: name, Rel: rel, Tags: tf.Tags, Pictures: len(tf.Images), Stat: st}
	if tf.Front != nil {
		f.Front = Hash(tf.Front)
	}
	return f, nil
}

func stat(path string) (Stat, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return Stat{}, err
	}
	return Stat{Size: info.Size(), ModTime: info.ModTime().UnixNano()}, nil
}

// images makes the mirror's covers from the album's: each track's from
// its embedded front cover, or the cover file when it has none, and the
// cover file's from the cover file, or the first embedded front. It makes
// only what the settings use, and each image once.
func images(a *inspect.Album, s Settings) (map[string]*Image, *Image, string) {
	if !s.embeds() && !s.coverFile() {
		return nil, nil, ""
	}
	policy := art.Policy{EmbedMax: s.ArtMax, Quality: s.Quality}
	var coverName string
	var coverData []byte
	for _, o := range a.Other {
		if !strings.Contains(o, "/") && art.IsCoverFile(o) {
			data, err := os.ReadFile(filepath.Join(a.Dir, o))
			if err != nil {
				return nil, nil, err.Error()
			}
			coverName, coverData = o, data
			break
		}
	}

	made := map[string]*Image{}
	var errs []string
	mk := func(data []byte, from string) *Image {
		key := Hash(data)
		if img, ok := made[key]; ok {
			return img
		}
		out, err := policy.Embedded(data)
		if err != nil {
			if msg := from + ": " + err.Error(); !slices.Contains(errs, msg) {
				errs = append(errs, msg)
			}
			return nil
		}
		img := &Image{Data: out, From: from}
		made[key] = img
		return img
	}

	var embedded map[string]*Image
	if s.embeds() {
		embedded = map[string]*Image{}
		for _, f := range a.Files {
			switch {
			case f.Front != nil:
				embedded[f.Name] = mk(f.Front, "the front cover in "+f.Name)
			case coverData != nil:
				embedded[f.Name] = mk(coverData, "the album's "+coverName)
			}
			if embedded[f.Name] == nil {
				delete(embedded, f.Name)
			}
		}
	}
	var cover *Image
	if s.coverFile() {
		if coverData != nil {
			cover = mk(coverData, "the album's "+coverName)
		} else {
			for _, f := range a.Files {
				if f.Front != nil {
					cover = mk(f.Front, "the front cover in "+f.Name)
					break
				}
			}
		}
	}
	return embedded, cover, strings.Join(errs, "; ")
}
