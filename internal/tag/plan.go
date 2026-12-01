package tag

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/match"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/tags"
)

// mappingFields are written on every released album, whatever tags.fields
// says: the release, the release track, and the recording, which find the
// release and map the files to its tracks.
var mappingFields = []string{"mb_albumid", "mb_releasetrackid", "mb_trackid"}

// Make plans the tag stage. A turnip.toml that does not parse is an
// *intent.Error; --keep naming a field it cannot keep is an error too.
// Problems with the album itself (a file that maps to no track, a
// required field with no value) are in Plan.Errors, and the plan still
// has a screen and a proposed turnip.toml to edit.
//
// turnip.toml is written whole only when it is created or the album
// changes kind (local or released). Otherwise turnip edits its text in
// place, keeping everything else the user wrote: mb_release for another
// release, and lines or tables it adds for --keep and new local tracks.
func Make(in Input) (*Plan, error) {
	pl := &planner{in: in, a: in.Album, allowed: map[string]bool{}}
	for _, name := range in.Fields {
		pl.allowed[name] = true
	}
	for _, name := range in.Keep {
		f, ok := meta.Lookup(name)
		if !ok || !f.Editable || !pl.allowed[name] {
			return nil, fmt.Errorf("--keep %s: not an editable field in tags.fields", name)
		}
	}
	pl.files = make([]intent.File, len(pl.a.Files))
	for i, f := range pl.a.Files {
		pl.files[i] = intent.File{Name: f.Name, AudioID: f.AudioID}
	}
	if in.Text != nil {
		cur, err := intent.Parse(in.Text, pl.files, in.Fields)
		if err != nil {
			return nil, err
		}
		pl.cur = cur
	}
	if !in.Target.Local && in.Release == nil {
		return nil, fmt.Errorf("release %s is needed to plan", in.Target.Release)
	}

	pl.p = &Plan{Dir: pl.a.Dir, Target: in.Target, Release: in.Release, Old: in.Disk}
	pl.track = make([]meta.Layer, len(pl.files))
	pl.keys = intent.Keys(pl.files)
	pl.seeded = make([]bool, len(pl.files))
	pl.adds = make([]meta.Layer, len(pl.files))
	for i := range pl.files {
		pl.track[i], pl.adds[i] = meta.Layer{}, meta.Layer{}
		if pl.cur == nil {
			continue
		}
		if e, ok := pl.cur.Entry(i); ok {
			pl.keys[i] = e.Key
			if e.Fields != nil {
				pl.track[i] = e.Fields.Clone()
			}
		}
	}
	pl.album, pl.albumAdds = meta.Layer{}, meta.Layer{}
	if pl.cur != nil && pl.cur.Album != nil {
		pl.album = pl.cur.Album.Clone()
	}
	if pl.cur != nil {
		pl.warnings = append(pl.warnings, pl.cur.Warnings...)
	}

	creation := !in.HasWas
	pl.switching = in.HasWas && (in.Was == "") != in.Target.Local
	if in.Target.Local {
		pl.local(creation)
	} else {
		pl.released(creation)
	}
	pl.finish()
	return pl.p, nil
}

type planner struct {
	in      Input
	a       *inspect.Album
	cur     *intent.Intent
	files   []intent.File
	allowed map[string]bool
	p       *Plan

	// base holds each file's release values, nil on a local album.
	base []meta.Values
	// album and track are the layers the effective fields come from;
	// keys the table key of each file.
	album meta.Layer
	track []meta.Layer
	keys  []string
	// albumAdds and adds are the values to add to turnip.toml's text:
	// --keep's, and a new local track's.
	albumAdds meta.Layer
	adds      []meta.Layer
	// seeded marks local files new to the album, seeded from their tags.
	seeded []bool
	// mapping is each file's release track ID.
	mapping []string
	// want holds the text tags each file gets.
	want []map[string][]string
	// replace is the whole turnip.toml to write, on creation or when the
	// album changes kind; switching is the latter.
	replace   *intent.Doc
	switching bool
	release   *string
	notes     []string
	warnings  []string
}

func (pl *planner) fail(format string, args ...any) {
	pl.p.Errors = append(pl.p.Errors, fmt.Sprintf(format, args...))
}

// mapTo maps the files onto a release, failing for files that map to
// nothing and for two files that claim one release track.
func (pl *planner) mapTo(r *mb.Release) []string {
	byTrack := map[string][]string{}
	for _, f := range pl.a.Files {
		if id := f.Values.Get("mb_releasetrackid"); id != "" {
			byTrack[id] = append(byTrack[id], f.Name)
		}
	}
	exists := map[string]bool{}
	for _, t := range r.Tracks() {
		exists[t.Track.ID] = true
	}
	for _, id := range slices.Sorted(maps.Keys(byTrack)) {
		if names := byTrack[id]; len(names) > 1 && exists[id] {
			pl.fail("%s claim the same release track; run turnip rename, which settles two names for one file",
				strings.Join(names, " and "))
		}
	}
	m := match.Map(r, Locals(pl.a))
	for i, id := range m.Tracks {
		if id == "" {
			pl.fail("%s maps to no track on the release; fix the files by hand or tag with --local", pl.a.Files[i].Name)
		}
	}
	return m.Tracks
}

func (pl *planner) released(creation bool) {
	r := pl.in.Release
	pl.mapping = pl.mapTo(r)
	pl.base = make([]meta.Values, len(pl.files))
	for i, id := range pl.mapping {
		pl.base[i], _ = meta.FromRelease(r, id)
		if pl.base[i] == nil {
			pl.base[i] = meta.Values{}
		}
	}
	pl.keep()
	redundant := pl.redundant()

	switch {
	case creation:
		d := intent.Released(r.ID, pl.files, pl.in.Fields)
		d.Album = pl.album
		for i := range d.Tables {
			d.Tables[i].Set = pl.track[i]
		}
		pl.replace = &d
	case pl.switching:
		// The local values become overrides only where they differ from
		// the release.
		for _, o := range redundant {
			if o.file < 0 {
				delete(pl.album, o.field)
			} else {
				delete(pl.track[o.file], o.field)
			}
		}
		d := intent.Doc{Release: r.ID, Gain: pl.cur.Gain, Art: pl.cur.Art, Fields: pl.in.Fields, Album: pl.album}
		for i, f := range pl.files {
			d.Tables = append(d.Tables, intent.Table{Key: pl.keys[i], Comment: f.Name, Set: pl.track[i]})
		}
		pl.replace = &d
		pl.notes = append(pl.notes, "local values equal to MusicBrainz are dropped; the rest stay as overrides")
	default:
		if pl.in.Was != r.ID {
			pl.release = &r.ID
		}
		for _, o := range redundant {
			pl.warnings = append(pl.warnings, o.describe(pl)+" equals MusicBrainz; delete the line")
		}
	}
}

// keep seeds --keep's fields from the tags, as overrides, where the layer
// does not set them already: an album-level field equal on every track
// under [album], anything else under each track.
func (pl *planner) keep() {
	for _, name := range pl.in.Keep {
		f, _ := meta.Lookup(name)
		vals := make([][]string, len(pl.a.Files))
		for i, file := range pl.a.Files {
			vals[i] = file.Values[name]
		}
		shared := f.Album && !slices.ContainsFunc(vals, func(v []string) bool { return !meta.Equal(v, vals[0]) })
		if shared && len(vals) > 0 {
			if _, set := pl.album.Lookup(name); !set && len(vals[0]) > 0 {
				pl.album[name] = slices.Clone(vals[0])
				pl.albumAdds[name] = slices.Clone(vals[0])
			}
			continue
		}
		for i, v := range vals {
			if _, set := pl.track[i].Lookup(name); !set && len(v) > 0 {
				pl.track[i][name] = slices.Clone(v)
				pl.adds[i][name] = slices.Clone(v)
			}
		}
	}
}

// override names one value in a layer: a file's table, or [album] when
// file is -1.
type override struct {
	file  int
	field string
}

func (o override) describe(pl *planner) string {
	if o.file < 0 {
		return fmt.Sprintf("[album] %s = %s", o.field, show(pl.album[o.field]))
	}
	return fmt.Sprintf("%s on %s = %s", o.field, pl.a.Files[o.file].Name, show(pl.track[o.file][o.field]))
}

// redundant lists the overrides equal to the release: a track's own
// value equal to its track's, or an [album] value equal on every track.
func (pl *planner) redundant() []override {
	var out []override
	for _, name := range pl.album.Names() {
		v := pl.album[name]
		if len(pl.base) > 0 && !slices.ContainsFunc(pl.base, func(b meta.Values) bool { return !meta.Equal(b[name], v) }) {
			out = append(out, override{file: -1, field: name})
		}
	}
	for i, l := range pl.track {
		for _, name := range l.Names() {
			if meta.Equal(l[name], pl.base[i][name]) {
				out = append(out, override{file: i, field: name})
			}
		}
	}
	return out
}

func (pl *planner) local(creation bool) {
	if creation || pl.switching {
		pl.goLocal()
		return
	}
	for i := range pl.files {
		if len(pl.track[i]) == 0 {
			pl.seed(i)
		}
	}
	pl.keep()
}

// goLocal writes every effective value the album has now into a new
// turnip.toml: the tags when it has none, else its release values with
// its overrides. The --keep fields come from the tags.
func (pl *planner) goLocal() {
	values := make([]meta.Values, len(pl.files))
	var mapping []string
	if pl.switching {
		if pl.in.Prior == nil {
			pl.fail("release %s is needed to go local", pl.in.Was)
		} else {
			mapping = match.Map(pl.in.Prior, Locals(pl.a)).Tracks
		}
	}
	for i, f := range pl.a.Files {
		if mapping == nil || mapping[i] == "" {
			values[i] = f.Values
		} else {
			base, _ := meta.FromRelease(pl.in.Prior, mapping[i])
			values[i] = pl.cur.Effective(i, base)
		}
		values[i] = pl.editable(values[i])
		for _, name := range pl.in.Keep {
			if v := f.Values[name]; len(v) > 0 {
				values[i][name] = slices.Clone(v)
			}
		}
	}
	d := intent.Local(pl.files, values, pl.in.Fields)
	if pl.cur != nil {
		d.Gain, d.Art = pl.cur.Gain, pl.cur.Art
	}
	pl.album = d.Album
	for i, t := range d.Tables {
		pl.track[i] = t.Set
	}
	pl.replace = &d
	if pl.switching {
		pl.notes = append(pl.notes, "every value is now in turnip.toml; the MUSICBRAINZ_* tags are removed")
	}
}

// seed fills a local file that turnip.toml has no values for from its
// own tags, leaving out what [album] already gives it.
func (pl *planner) seed(i int) {
	vals := pl.editable(pl.a.Files[i].Values)
	for _, name := range slices.Sorted(maps.Keys(vals)) {
		if v, ok := pl.album.Lookup(name); ok && meta.Equal(v, vals[name]) {
			continue
		}
		pl.track[i][name] = vals[name]
		pl.adds[i][name] = vals[name]
	}
	pl.seeded[i] = len(pl.track[i]) > 0
}

// editable keeps the editable fields in tags.fields.
func (pl *planner) editable(v meta.Values) meta.Values {
	out := meta.Values{}
	for name, vals := range v {
		if f, ok := meta.Lookup(name); ok && f.Editable && pl.allowed[name] && len(vals) > 0 {
			out[name] = slices.Clone(vals)
		}
	}
	return out
}

// edits are the changes to make to turnip.toml's text.
func (pl *planner) edits() intent.Edits {
	e := intent.Edits{Release: pl.release, Fields: pl.in.Fields, Album: pl.albumAdds}
	for i, add := range pl.adds {
		if len(add) > 0 {
			e.Tables = append(e.Tables, intent.Table{Key: pl.keys[i], Comment: pl.files[i].Name, Set: add})
		}
	}
	if len(e.Album) == 0 {
		e.Album = nil
	}
	return e
}

// finish computes the effective fields and the tags they give, the
// turnip.toml to write, and the screen.
func (pl *planner) finish() {
	p := pl.p
	written := maps.Clone(pl.allowed)
	media := 0
	if !pl.in.Target.Local {
		for _, name := range mappingFields {
			written[name] = true
		}
		media = len(pl.in.Release.Media)
	}
	eff := make([]meta.Values, len(pl.files))
	for i := range pl.files {
		var base meta.Values
		if pl.base != nil {
			base = pl.base[i]
		}
		all := meta.Resolve(base, pl.track[i], pl.album)
		eff[i] = meta.Values{}
		for name, v := range all {
			if written[name] {
				eff[i][name] = v
			}
		}
	}
	p.Effective = meta.Derive(eff, media)

	pl.want = make([]map[string][]string, len(pl.files))
	for i, f := range pl.a.Files {
		unmapped := pl.mapping != nil && pl.mapping[i] == ""
		for _, field := range meta.Fields() {
			if field.Required && !unmapped && p.Effective[i].Get(field.Name) == "" {
				pl.fail("%s has no %s; set it in %s", f.Name, field.Name, intent.FileName)
			}
		}
		want := map[string][]string{}
		for tag, v := range meta.Tags(p.Effective[i]) {
			if f, ok := meta.ForTag(tag); ok && written[f.Name] {
				want[tag] = v
			}
		}
		pl.want[i] = want
		if !tags.SameTags(textTags(f.Tags), want) {
			p.Edits = append(p.Edits, retag.For(f, tags.Change{Text: want}))
		}
	}

	if pl.replace != nil {
		p.Intent = intent.Render(*pl.replace)
		p.Gain, p.Art = pl.replace.Gain, pl.replace.Art
	} else {
		p.Intent = intent.Edit(pl.in.Text, pl.edits())
		p.Gain, p.Art = pl.cur.Gain, pl.cur.Art
	}
	p.Proposed = p.Intent
	if bytes.Equal(p.Intent, pl.in.Disk) {
		p.Intent = nil
	}
	p.Backup = pl.switching && pl.in.Disk != nil
	if pl.in.Raw != nil && pl.in.Release != nil {
		p.CacheID, p.CacheRaw = pl.in.Release.ID, pl.in.Raw
	}
	pl.screen()
}

// textTags returns a file's tags without the ReplayGain ones, which tag
// does not own.
func textTags(all map[string][]string) map[string][]string {
	out := map[string][]string{}
	for k, v := range all {
		if !tags.IsGain(k) {
			out[k] = v
		}
	}
	return out
}

func show(v []string) string {
	if len(v) == 0 {
		return "[]"
	}
	return fmt.Sprintf("%q", strings.Join(v, "; "))
}
