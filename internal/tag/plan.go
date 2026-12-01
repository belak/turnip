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
	pl.keys = make([]string, len(pl.files))
	pl.seeded = make([]bool, len(pl.files))
	pl.names = make([]string, len(pl.files))
	final := make([]intent.File, len(pl.files))
	for i, f := range pl.files {
		pl.names[i] = f.Name
		if in.Names != nil {
			pl.names[i] = in.Names[i]
		}
		final[i] = intent.File{Name: pl.names[i], AudioID: f.AudioID}
	}
	pl.final = final
	defaults := intent.Keys(final)
	for i := range pl.files {
		pl.keys[i] = defaults[i]
		if pl.cur != nil {
			if e, ok := pl.cur.Entry(i); ok {
				pl.keys[i], pl.hasEntry = e.Key, append(pl.hasEntry, i)
				pl.track[i] = e.Fields.Clone()
				if e.Name != "" && e.Name != pl.names[i] {
					// A qualified key names the file; it follows the
					// rename, which needs a rewrite.
					pl.keys[i], pl.rekey = e.AudioID+":"+pl.names[i], true
				}
			}
		}
		if pl.track[i] == nil {
			pl.track[i] = meta.Layer{}
		}
	}
	if pl.cur != nil {
		pl.album = pl.cur.Album.Clone()
		pl.warnings = append(pl.warnings, pl.cur.Warnings...)
	}
	if pl.album == nil {
		pl.album = meta.Layer{}
	}

	if in.Target.Local {
		pl.local()
	} else {
		pl.released()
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
	// album and track are the layers to apply and write; keys the table
	// key of each file.
	album meta.Layer
	track []meta.Layer
	keys  []string
	// hasEntry lists the files with a table in turnip.toml.
	hasEntry []int
	// names are the files' names after any rename, and rekey is set when
	// a qualified key has to follow one.
	names []string
	final []intent.File
	rekey bool
	// seeded marks local files new to the album, seeded from their tags.
	seeded []bool
	// mapping is each file's release track ID; positions their disc and
	// number on the release.
	mapping []string
	// want holds the text tags each file gets.
	want    []map[string][]string
	rewrite bool
	doc     intent.Doc
	// overrides lists what a rewrite did to the overrides, for the screen.
	overrides []string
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

func (pl *planner) released() {
	r := pl.in.Release
	pl.mapping = pl.mapTo(r)
	pl.base = make([]meta.Values, len(pl.files))
	for i, id := range pl.mapping {
		pl.base[i], _ = meta.FromRelease(r, id)
		if pl.base[i] == nil {
			pl.base[i] = meta.Values{}
		}
	}

	creation := !pl.in.HasWas
	rematch := pl.in.HasWas && pl.in.Was != r.ID
	keepAdded := pl.keep()
	pl.rewrite = creation || rematch || keepAdded || pl.rekey

	redundant := pl.redundant()
	if pl.in.Refresh && !pl.rewrite {
		pl.doc = pl.releasedDoc(redundant)
		pl.rewrite = intent.StaleBase(pl.in.Text, intent.Render(pl.doc))
	}
	if pl.rewrite {
		pl.drop(redundant, rematch || pl.in.Refresh)
	} else {
		for _, r := range redundant {
			pl.warnings = append(pl.warnings, fmt.Sprintf("%s equals MusicBrainz; removed at the next rewrite", r.describe(pl)))
		}
	}
	if rematch {
		pl.keptOverrides()
	}
	pl.doc = pl.releasedDoc(nil)
}

// keep seeds --keep's fields from the tags, as overrides. It reports
// whether that changed any layer.
func (pl *planner) keep() bool {
	changed := false
	for _, name := range pl.in.Keep {
		f, _ := meta.Lookup(name)
		vals := make([][]string, len(pl.a.Files))
		for i, file := range pl.a.Files {
			vals[i] = file.Values[name]
		}
		shared := f.Album && !slices.ContainsFunc(vals, func(v []string) bool { return !meta.Equal(v, vals[0]) })
		if shared && len(vals) > 0 && len(vals[0]) > 0 {
			if cur, ok := pl.album.Lookup(name); !ok || !meta.Equal(cur, vals[0]) {
				pl.album[name] = slices.Clone(vals[0])
				changed = true
			}
			continue
		}
		for i, v := range vals {
			if len(v) == 0 {
				continue
			}
			if cur, ok := pl.track[i].Lookup(name); !ok || !meta.Equal(cur, v) {
				pl.track[i][name] = slices.Clone(v)
				changed = true
			}
		}
	}
	return changed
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

// drop removes redundant overrides, noting each on the screen when show
// is set.
func (pl *planner) drop(redundant []override, show bool) {
	for _, r := range redundant {
		if show {
			pl.overrides = append(pl.overrides, "dropped  "+r.describe(pl)+"  (now equals MusicBrainz)")
		}
		if r.file < 0 {
			delete(pl.album, r.field)
		} else {
			delete(pl.track[r.file], r.field)
		}
	}
}

// keptOverrides lists the overrides a rematch keeps, and for [album]
// values the tracks they still change.
func (pl *planner) keptOverrides() {
	for _, name := range pl.album.Names() {
		var changes []string
		for i := range pl.files {
			if _, own := pl.track[i].Lookup(name); !own && !meta.Equal(pl.base[i][name], pl.album[name]) {
				changes = append(changes, pl.pos(i))
			}
		}
		line := "kept     " + override{file: -1, field: name}.describe(pl)
		if len(changes) > 0 && len(changes) < len(pl.files) {
			line += "  (changes " + strings.Join(changes, ", ") + ")"
		}
		pl.overrides = append(pl.overrides, line)
	}
	for i, l := range pl.track {
		for _, name := range l.Names() {
			pl.overrides = append(pl.overrides, fmt.Sprintf("kept     %s  (MB: %s)",
				override{file: i, field: name}.describe(pl), show(pl.base[i][name])))
		}
	}
}

// releasedDoc is the turnip.toml a rewrite writes on a released album:
// every table on creation, else the tables that exist plus any --keep
// needed. without lists overrides to leave out.
func (pl *planner) releasedDoc(without []override) intent.Doc {
	skip := map[override]bool{}
	for _, o := range without {
		skip[o] = true
	}
	layer := func(l meta.Layer, file int) meta.Layer {
		out := meta.Layer{}
		for k, v := range l {
			if !skip[override{file: file, field: k}] {
				out[k] = v
			}
		}
		return out
	}
	d := intent.Doc{Release: pl.in.Release.ID, Fields: pl.in.Fields, Album: layer(pl.album, -1), Base: pl.base}
	if pl.cur != nil {
		d.Gain, d.Art = pl.cur.Gain, pl.cur.Art
	}
	for i := range pl.files {
		set := layer(pl.track[i], i)
		if pl.cur != nil && !slices.Contains(pl.hasEntry, i) && len(set) == 0 {
			continue
		}
		d.Tables = append(d.Tables, intent.Table{Key: pl.keys[i], Comment: pl.names[i], Set: set, Base: pl.base[i]})
	}
	return d
}

func (pl *planner) local() {
	switch {
	case !pl.in.HasWas || pl.in.Was != "":
		pl.goLocal()
	default:
		for i := range pl.files {
			if len(pl.track[i]) == 0 {
				pl.seed(i)
			}
		}
		if pl.keep() || pl.rekey {
			pl.rewrite = true
		}
	}
	d := intent.Doc{Fields: pl.in.Fields, Album: pl.album}
	if pl.cur != nil {
		d.Gain, d.Art = pl.cur.Gain, pl.cur.Art
	}
	for i := range pl.files {
		if pl.cur != nil && pl.cur.Local() && !slices.Contains(pl.hasEntry, i) && len(pl.track[i]) == 0 {
			continue
		}
		d.Tables = append(d.Tables, intent.Table{Key: pl.keys[i], Comment: pl.names[i], Set: pl.track[i]})
	}
	pl.doc = d
}

// goLocal writes every effective value the album has now into the
// layers: the tags when it has no turnip.toml, else its release values
// with its overrides. The --keep fields come from the tags.
func (pl *planner) goLocal() {
	pl.rewrite = true
	values := make([]meta.Values, len(pl.files))
	var mapping []string
	fromRelease := pl.in.HasWas && pl.in.Was != "" && pl.cur != nil
	if fromRelease {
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
	d := intent.Local(pl.final, values, pl.in.Fields)
	pl.album = d.Album
	for i, t := range d.Tables {
		pl.track[i] = t.Set
	}
	pl.hasEntry = nil
	for i := range pl.files {
		pl.hasEntry = append(pl.hasEntry, i)
	}
	if fromRelease {
		pl.overrides = append(pl.overrides, "every value is now in turnip.toml; the MUSICBRAINZ_* tags are removed")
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
	}
	if len(pl.track[i]) > 0 {
		pl.seeded[i] = true
		pl.rewrite = true
	}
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

	text := pl.in.Text
	switch {
	case pl.rewrite:
		p.Intent = intent.Render(pl.doc)
		text = p.Intent
	case !bytes.Equal(pl.in.Text, pl.in.Disk):
		p.Intent = pl.in.Text
	}
	if p.Intent != nil && bytes.Equal(p.Intent, pl.in.Disk) {
		p.Intent = nil
	}
	p.Proposed = text
	switch {
	case pl.rewrite:
		p.Gain, p.Art = pl.doc.Gain, pl.doc.Art
	case pl.cur != nil:
		p.Gain, p.Art = pl.cur.Gain, pl.cur.Art
	}
	p.Backup = pl.in.Disk != nil && p.Intent != nil && !intent.OnlyBaseChanged(pl.in.Disk, p.Intent)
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
		return `""`
	}
	return fmt.Sprintf("%q", strings.Join(v, "; "))
}
