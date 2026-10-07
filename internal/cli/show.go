package cli

import (
	"context"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
	"github.com/belak/turnip/internal/scan"
	"github.com/belak/turnip/internal/tags"
)

// masterExt is the extension of every master file.
const masterExt = ".flac"

// maxCell bounds the width of a value in the show table.
const maxCell = 60

// editionSuffixRe finds an existing beets aunique suffix at the end of an
// album directory name.
var editionSuffixRe = regexp.MustCompile(` \[[^\[\]]*\]$`)

func (a *app) showCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("show").SetParent(parent)
	// Without a catalog every show reads the files, so --check changes
	// nothing yet.
	flags.Bool(0, "check", "re-read the album's files first (always true without a catalog)")
	return &ff.Command{
		Name:      "show",
		Usage:     "turnip show [--check] PATH...",
		ShortHelp: "show desired versus actual tags and paths",
		LongHelp: "Finds the album directories under each PATH and prints, per album,\n" +
			"the desired value of every registry field and path next to what the\n" +
			"files hold. Rows marked * differ. Without a catalog the files' own\n" +
			"tags are the desired metadata, so differences come from derived\n" +
			"fields and the path rules. Changes nothing.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) == 0 {
				return usageErr(fmt.Errorf("show needs at least one PATH"))
			}
			return a.show(ctx, args)
		},
	}
}

// shownAlbum is one album's comparison, kept for the cross-album checks.
type shownAlbum struct {
	dir     string
	desired string
}

func (a *app) show(_ context.Context, args []string) error {
	cfg, _, err := a.loadConfig(true)
	if err != nil {
		return err
	}
	r, err := paths.New(cfg.Paths)
	if err != nil {
		return usageErr(err)
	}
	master, err := filepath.EvalSymlinks(cfg.Library.Master)
	if err != nil {
		return failureErr(err)
	}

	s := &shower{renderer: r, master: master, out: a.stdout, errOut: a.stderr}
	for _, arg := range args {
		s.showPath(arg)
	}
	s.crossAlbum()
	s.summary()

	if s.errors > 0 {
		return failureErr(errPartial)
	}
	return nil
}

type shower struct {
	renderer *paths.Renderer
	master   string
	out      io.Writer
	errOut   io.Writer

	shown   []shownAlbum
	albums  int
	match   int
	differ  int
	outside int
	errors  int
}

func (s *shower) warn(format string, args ...any) {
	fmt.Fprintf(s.errOut, "turnip: "+format+"\n", args...)
}

func (s *shower) showPath(arg string) {
	path, err := filepath.Abs(arg)
	if err == nil {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		s.warn("%s: %v", arg, err)
		s.errors++
		return
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		s.warn("%s: not a directory", arg)
		s.errors++
		return
	}

	res := scan.Walk(path)
	for _, err := range res.Errs {
		s.warn("%v", err)
		s.errors++
	}
	for _, dir := range res.Nested {
		s.warn("audio below an album directory, not shown: %s", dir)
	}
	if len(res.Albums) == 0 {
		s.warn("%s: no album directories found", arg)
	}
	for _, sa := range res.Albums {
		s.showAlbum(inspect.Read(sa))
	}
}

// relToMaster returns path relative to the master root, if it is inside.
func (s *shower) relToMaster(path string) (string, bool) {
	rel, err := filepath.Rel(s.master, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

func (s *shower) showAlbum(al *inspect.Album) {
	s.albums++
	for _, err := range al.Errs {
		s.warn("%v", err)
		s.errors++
	}
	if len(al.Files) == 0 {
		return
	}
	m := al.Meta

	actualDir, inMaster := s.relToMaster(al.Dir)
	rendered := s.renderer.Album(m, "", masterExt)
	editionSuffix := ""
	if inMaster && rendered.Dir != actualDir {
		// An existing beets aunique suffix becomes the edition suffix, as
		// adoption records it, when the album directory name otherwise
		// matches.
		if cand := editionSuffixRe.FindString(filepath.Base(actualDir)); cand != "" {
			withSuffix := s.renderer.Album(m, cand, masterExt)
			if filepath.Base(withSuffix.Dir) == filepath.Base(actualDir) {
				rendered, editionSuffix = withSuffix, cand
			}
		}
	}

	fmt.Fprintf(s.out, "== %s\n", al.Dir)
	fmt.Fprintln(s.out, header(m))

	w := tabwriter.NewWriter(s.out, 0, 0, 2, ' ', 0)
	row := func(differs bool, field, mb, pinned, desired, file string) {
		mark := " "
		if differs {
			mark = "*"
		}
		fmt.Fprintf(w, "%s%s\t%s\t%s\t%s\t%s\n", mark, field, mb, pinned, desired, file)
	}
	row(false, "Field", "MusicBrainz", "Pinned", "Desired", "File")

	for _, f := range meta.ScopeFields(meta.AlbumScope) {
		if f.Type == meta.Image {
			row(false, f.Name, "-", "-", "-", cell(s.artSummary(al)))
			continue
		}
		desired := m.Value(f.Name)
		file, mixed := albumFileValue(al.Files, f)
		if desired == "" && file == "" {
			continue
		}
		differs := mixed || (len(f.Tags) > 0 && !sameValue(f, desired, file))
		row(differs, f.Name, "-", "-", cell(dash(desired)), cell(dash(file)))
	}

	pathDiffers := false
	trackErrs := 0
	for i, t := range m.Tracks {
		f := al.Files[i]
		label := trackLabel(m, t)

		for _, field := range meta.ScopeFields(meta.TrackScope) {
			values := f.Values(field)
			file := strings.Join(values, "; ")
			if field.Type == meta.Analysis {
				if file != "" {
					row(false, field.Name+" "+label, "-", "-", "-", cell(file))
				}
				continue
			}
			desired := t.Value(field.Name)
			if desired == "" && file == "" {
				continue
			}
			row(!sameValue(field, desired, file), field.Name+" "+label, "-", "-", cell(dash(desired)), cell(dash(file)))
		}

		actual := f.Path
		if rel, ok := s.relToMaster(f.Path); ok {
			actual = rel
		}
		if err := rendered.TrackErrs[i]; err != nil {
			row(true, "path "+label, "-", "-", "error: "+err.Error(), actual)
			trackErrs++
			continue
		}
		desired := rendered.Tracks[i]
		differs := !inMaster || desired != actual
		pathDiffers = pathDiffers || differs
		row(differs, "path "+label, "-", "-", desired, actual)

		if unmanaged := f.Unmanaged(); len(unmanaged) > 0 {
			row(false, "stripped "+label, "-", "-", "-", strings.Join(unmanaged, ", "))
		}
	}
	if err := w.Flush(); err != nil {
		s.warn("%v", err)
	}

	for _, err := range rendered.Errs {
		fmt.Fprintf(s.out, "path error: %v\n", err)
		trackErrs++
	}
	if editionSuffix != "" {
		fmt.Fprintf(s.out, "edition suffix from directory: %q\n", editionSuffix)
	}

	switch {
	case trackErrs > 0:
		s.errors++
		fmt.Fprintln(s.out, "path: error")
	case !inMaster:
		s.outside++
		fmt.Fprintf(s.out, "path: outside the master root; would be placed at %s\n", rendered.Dir)
	case pathDiffers:
		s.differ++
		fmt.Fprintf(s.out, "path: differs; would move to %s\n", rendered.Dir)
	default:
		s.match++
		fmt.Fprintln(s.out, "path: matches")
	}
	fmt.Fprintln(s.out)

	if trackErrs == 0 {
		s.shown = append(s.shown, shownAlbum{dir: al.Dir, desired: rendered.Dir})
	}
}

// crossAlbum reports albums whose desired directories collide after case
// folding; each needs an edition suffix.
func (s *shower) crossAlbum() {
	byKey := map[string][]shownAlbum{}
	var keys []string
	for _, al := range s.shown {
		key := paths.Fold(al.desired)
		if _, ok := byKey[key]; !ok {
			keys = append(keys, key)
		}
		byKey[key] = append(byKey[key], al)
	}
	for _, key := range keys {
		group := byKey[key]
		if len(group) < 2 {
			continue
		}
		s.errors++
		fmt.Fprintf(s.out, "collision: %d albums render to %s:\n", len(group), group[0].desired)
		for _, al := range group {
			fmt.Fprintf(s.out, "  %s\n", al.dir)
		}
	}
}

func (s *shower) summary() {
	fmt.Fprintf(s.out, "%d albums: %d paths match, %d differ, %d outside master, %d with errors\n",
		s.albums, s.match, s.differ, s.outside, s.errors)
}

func header(m *meta.Album) string {
	mb := "no mb id"
	if m.MBAlbumID != "" {
		mb = "mb:" + m.MBAlbumID
	}
	year := ""
	if m.Year != 0 {
		year = fmt.Sprintf(" (%d)", m.Year)
	}
	return fmt.Sprintf("%s%s  %s  %s  not catalogued; read from files now", dash(m.Album), year, dash(m.AlbumArtist), mb)
}

// trackLabel is "(N)", or "(D.NN)" on multi-disc albums.
func trackLabel(m *meta.Album, t *meta.Track) string {
	if m.Discs > 1 {
		return fmt.Sprintf("(%d.%02d)", t.Disc, t.Number)
	}
	return fmt.Sprintf("(%d)", t.Number)
}

// albumFileValue summarizes an album field across files. When the files
// disagree it lists each value with its count and reports mixed.
func albumFileValue(files []*tags.File, f meta.Field) (string, bool) {
	if len(f.Tags) == 0 {
		return "", false
	}
	counts := map[string]int{}
	var order []string
	for _, file := range files {
		v := strings.Join(file.Values(f), "; ")
		if counts[v] == 0 {
			order = append(order, v)
		}
		counts[v]++
	}
	if len(order) == 1 {
		return order[0], false
	}
	parts := make([]string, 0, len(order))
	for _, v := range order {
		parts = append(parts, fmt.Sprintf("%s (%d)", dash(v), counts[v]))
	}
	return "mixed: " + strings.Join(parts, ", "), true
}

// sameValue compares a desired value with a file's, by the field's type.
// Absent equals zero for numbers and false for flags.
func sameValue(f meta.Field, desired, file string) bool {
	switch f.Type {
	case meta.Int:
		return meta.ParseInt(desired) == meta.ParseInt(file)
	case meta.Bool:
		return meta.ParseBool(desired) == meta.ParseBool(file)
	default:
		return desired == file
	}
}

// artSummary lists image files in the album directory and the embedded
// pictures.
func (s *shower) artSummary(al *inspect.Album) string {
	var parts []string
	for _, name := range al.Other {
		ext := strings.ToLower(filepath.Ext(name))
		if !slices.Contains([]string{".jpg", ".jpeg", ".png"}, ext) {
			continue
		}
		parts = append(parts, name+" "+imageSize(filepath.Join(al.Dir, name)))
	}

	embedded := map[string]int{}
	var order []string
	for _, f := range al.Files {
		for _, img := range f.Images {
			desc := fmt.Sprintf("embedded %s %dx%d", strings.ToLower(img.Type), img.Width, img.Height)
			if embedded[desc] == 0 {
				order = append(order, desc)
			}
			embedded[desc]++
		}
	}
	for _, desc := range order {
		parts = append(parts, fmt.Sprintf("%s (%d/%d)", desc, embedded[desc], len(al.Files)))
	}
	return dash(strings.Join(parts, ", "))
}

func imageSize(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return "unreadable"
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return "undecodable"
	}
	return fmt.Sprintf("%dx%d", cfg.Width, cfg.Height)
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// cell flattens and truncates a value for the table.
func cell(s string) string {
	s = strings.NewReplacer("\r\n", `\n`, "\n", `\n`, "\t", `\t`).Replace(s)
	if r := []rune(s); len(r) > maxCell {
		return string(r[:maxCell-1]) + "…"
	}
	return s
}
