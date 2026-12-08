package tag

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/paths"
)

// rendered is where the path template puts the album and each file, by
// the planned values and turnip.toml's path values: the album directory,
// and each file's name ("" where it renders none). Nil without a
// renderer.
func (pl *planner) rendered() (dir string, names []string) {
	if pl.in.Paths == nil {
		return "", nil
	}
	exts := make([]string, len(pl.files))
	for i, f := range pl.files {
		exts[i] = strings.ToLower(filepath.Ext(f.Name))
	}
	r := pl.in.Paths.Album(paths.Overlay(pl.p.Effective, pl.in.Cur.PathLayers(len(pl.files))), exts)
	names = make([]string, len(pl.files))
	for i, rel := range r.Tracks {
		if rel != "" {
			names[i] = filepath.Base(rel)
		}
	}
	return r.Dir, names
}

// labels name each file's table: its name after fix, or where that
// cannot be rendered, its number and title (intent.Labels).
func (pl *planner) labels() []string {
	out := intent.Labels(pl.files, pl.p.Effective)
	_, names := pl.rendered()
	for i, n := range names {
		if n != "" {
			out[i] = n
		}
	}
	return out
}

// keyLabels are labels by table key: files that share audio share a
// table, labelled with each of their names.
func (pl *planner) keyLabels() map[string]string {
	labels := pl.labels()
	out := map[string]string{}
	for i, f := range pl.files {
		if l, ok := out[f.AudioID]; ok {
			out[f.AudioID] = l + ", " + labels[i]
		} else {
			out[f.AudioID] = labels[i]
		}
	}
	return out
}

// reference is the editor's reference block: what each field resolves to
// now, for the [album] table and each file's.
func (pl *planner) reference() []byte {
	p := pl.p
	if len(pl.files) == 0 {
		return nil
	}
	var fields []meta.Field
	for _, f := range meta.Fields() {
		if f.Editable && !f.Detail && pl.allowed[f.Name] {
			fields = append(fields, f)
		}
	}
	shared := func(name string) bool {
		return !slices.ContainsFunc(p.Effective, func(v meta.Values) bool { return !slices.Equal(v[name], p.Effective[0][name]) })
	}
	base := func(i int, name string) ([]string, bool) {
		if pl.base == nil {
			return nil, false
		}
		return pl.base[i][name], true
	}

	dir, _ := pl.rendered()
	album := intent.RefTable{Label: dir}
	if dir != "" {
		album.Label += "/"
	}
	for _, f := range fields {
		if !f.Album || !shared(f.Name) {
			continue
		}
		if len(p.Effective[0][f.Name]) == 0 {
			album.Also = append(album.Also, f.Name)
			continue
		}
		rf := intent.RefField{Name: f.Name, Value: p.Effective[0][f.Name]}
		if _, ok := pl.album.Lookup(f.Name); ok {
			rf.Set = true
			rf.Base, rf.HasBase = base(0, f.Name)
			if rf.HasBase && slices.ContainsFunc(pl.base, func(b meta.Values) bool { return !slices.Equal(b[f.Name], rf.Base) }) {
				rf.Base, rf.HasBase = nil, false
			}
		}
		album.Fields = append(album.Fields, rf)
	}
	if pl.in.Cur != nil {
		album.Fields = append(album.Fields, pathFields(pl.in.Cur.AlbumPath)...)
	}
	tables := []intent.RefTable{album}

	labels := pl.keyLabels()
	seen := map[string]bool{}
	for _, i := range meta.Order(p.Effective, pl.in.Album.Names()) {
		key := pl.files[i].AudioID
		if seen[key] {
			continue
		}
		seen[key] = true
		t := intent.RefTable{Key: key, Label: labels[key]}
		for _, f := range fields {
			if f.Album && shared(f.Name) {
				continue
			}
			v := p.Effective[i][f.Name]
			if len(v) == 0 {
				t.Also = append(t.Also, f.Name)
				continue
			}
			rf := intent.RefField{Name: f.Name, Value: v}
			if _, ok := pl.track[i].Lookup(f.Name); ok {
				rf.Set = true
				rf.Base, rf.HasBase = base(i, f.Name)
			}
			t.Fields = append(t.Fields, rf)
		}
		if pl.in.Cur != nil {
			if e, ok := pl.in.Cur.Entry(i); ok {
				t.Fields = append(t.Fields, pathFields(e.Path)...)
			}
		}
		tables = append(tables, t)
	}
	return intent.Reference(tables)
}

// pathFields lists a path table's values, all set in turnip.toml.
func pathFields(l meta.Layer) []intent.RefField {
	var out []intent.RefField
	for _, name := range l.Names() {
		out = append(out, intent.RefField{Name: "path." + name, Value: l[name], Set: true})
	}
	return out
}
