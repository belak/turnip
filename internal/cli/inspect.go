package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/meta"
)

func (a *app) inspectCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("inspect").SetParent(parent)
	return &ff.Command{
		Name:      "inspect",
		Usage:     "turnip inspect DIR|FILE",
		ShortHelp: "print each audio file's format, audio ID, tags, and pictures",
		LongHelp: "Prints what turnip reads from an album's audio files, or from one\n" +
			"file: the format, the audio ID that keys its turnip.toml table, every\n" +
			"tag, and the embedded pictures, as comments. After them comes a\n" +
			"[track] table holding the file's tags.fields values, to paste into\n" +
			"turnip.toml. For a directory, tags every file shares are listed once\n" +
			"at the top. Values the album's [album] table already gives are left\n" +
			"out of the tables; without a turnip.toml, the album fields every file\n" +
			"shares form an [album] table at the top, as tag --local would write\n" +
			"it. Nothing is written.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("inspect takes one directory or file"))
			}
			return a.inspect(ctx, args[0])
		},
	}
}

func (a *app) inspect(ctx context.Context, arg string) error {
	s, err := a.openAlbum(ctx, arg)
	if err != nil {
		return err
	}
	// The files to print: one, when arg names one.
	var files []int
	if info, err := os.Stat(arg); err == nil && !info.IsDir() {
		name := filepath.Base(arg)
		if !inspect.IsAudio(name) {
			return usageErr(fmt.Errorf("%s: not an audio file", arg))
		}
		i := slices.IndexFunc(s.album.Files, func(f inspect.File) bool { return f.Name == name })
		if i < 0 {
			return usageErr(fmt.Errorf("%s: not an audio file in %s", arg, s.album.Dir))
		}
		files = append(files, i)
	} else {
		for i := range s.album.Files {
			files = append(files, i)
		}
	}
	fields := s.cfg.Tags.Fields
	w := &errWriter{w: a.stdout}

	// A broken turnip.toml is reported, not fatal: inspect is for
	// debugging the album.
	if err := s.readIntent(); err != nil {
		w.printf("# turnip.toml: %v\n\n", err)
	}
	var album meta.Layer
	var common map[string][]string
	if len(files) > 1 {
		common = commonTags(s.album.Files)
		w.printf("# album: %s\n# tags on every file:\n", s.album.Dir)
		writeTags(w, common)
	}
	switch {
	case s.cur != nil:
		album = s.cur.Album
	case len(files) > 1:
		album = meta.Layer{}
		for name, v := range intent.Shared(fields, s.album.Values()) {
			if len(v) > 0 {
				album[name] = v
			}
		}
		if len(album) > 0 {
			w.write(intent.RenderAlbum(fields, album))
		}
	}

	for n, i := range files {
		f := s.album.Files[i]
		if n > 0 || len(files) > 1 {
			w.printf("\n")
		}
		au := f.Audio
		format := fmt.Sprintf("%s, %s, %d Hz, %d ch", strings.ToUpper(au.Format), length(au.Length), au.SampleRate, au.Channels)
		if au.BitDepth > 0 {
			format += fmt.Sprintf(", %d-bit", au.BitDepth)
		}
		w.printf("# file: %s\n# format: %s\n# audio id: %s\n", f.Name, format, f.AudioID)
		if s.cur != nil {
			if _, ok := s.cur.Entry(i); ok {
				w.printf("# turnip.toml has this table\n")
			}
		}
		own := map[string][]string{}
		for k, v := range f.Tags {
			if _, ok := common[k]; !ok {
				own[k] = v
			}
		}
		if len(own) > 0 {
			w.printf("# tags:\n")
			writeTags(w, own)
		}
		for _, img := range f.Images {
			w.printf("# picture: %s, %s, %dx%d\n", img.Type, img.MIME, img.Width, img.Height)
		}

		set := meta.Layer{}
		for name, v := range f.Values {
			fld, ok := meta.Lookup(name)
			if !ok || !fld.Editable || len(v) == 0 {
				continue
			}
			if av, ok := album.Lookup(name); ok && slices.Equal(av, v) {
				continue
			}
			set[name] = slices.Clone(v)
		}
		w.write(intent.RenderTable(fields, intent.Table{Key: f.AudioID, Comment: f.Name, Set: set}))
	}
	return w.err
}

// commonTags returns the tags every file holds with the same values.
func commonTags(files []inspect.File) map[string][]string {
	out := map[string][]string{}
	for k, v := range files[0].Tags {
		if !slices.ContainsFunc(files, func(f inspect.File) bool { return !slices.Equal(f.Tags[k], v) }) {
			out[k] = v
		}
	}
	return out
}

// writeTags writes tags as comment lines, one per value, sorted by name.
func writeTags(w *errWriter, t map[string][]string) {
	for _, k := range slices.Sorted(maps.Keys(t)) {
		for _, v := range t[k] {
			w.printf("#   %s = %s\n", k, oneLineTag(v))
		}
	}
}

// errWriter keeps the first write error, so a run of writes checks once.
type errWriter struct {
	w   io.Writer
	err error
}

func (w *errWriter) printf(format string, args ...any) {
	if w.err == nil {
		_, w.err = fmt.Fprintf(w.w, format, args...)
	}
}

func (w *errWriter) write(p []byte) {
	if w.err == nil {
		_, w.err = w.w.Write(p)
	}
}

// length formats a duration as m:ss.
func length(d time.Duration) string {
	s := int((d + time.Second/2) / time.Second)
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// oneLineTag keeps a tag value on its comment line.
func oneLineTag(s string) string {
	return strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(s)
}
