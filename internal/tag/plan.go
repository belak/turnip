package tag

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"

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

// Make plans the tag stage. A request turnip.toml already answers
// (another release, --local, or --keep, which only seed a new file), or
// a --keep field CheckKeep refuses, is a *RequestError. Problems with
// the album itself (a file that maps to no track, a required field with
// no value) are in Plan.Errors, and the plan still has a screen and a
// proposed turnip.toml to edit.
//
// turnip creates turnip.toml, with a table for every track, for a local
// album or when --keep seeds overrides; a released album without
// overrides needs none, since its tags name the release. After that the
// file is the user's: it is written only as the user saved it in the
// editor.
func Make(in Input) (*Plan, error) {
	if err := CheckKeep(in.Keep, in.Fields); err != nil {
		return nil, err
	}
	if err := Settled(in.Target, in.Keep, in.Cur); err != nil {
		return nil, err
	}
	if !in.Target.Local && in.Release == nil {
		return nil, fmt.Errorf("release %s is needed to plan", in.Target.Release)
	}

	files := intent.Files(in.Album)
	pl := &planner{
		in:      in,
		files:   files,
		allowed: map[string]bool{},
		p:       &Plan{Dir: in.Album.Dir, Target: in.Target, Release: in.Release},
		album:   meta.Layer{},
		track:   make([]meta.Layer, len(files)),
		seeded:  make([]bool, len(files)),
	}
	for _, name := range in.Fields {
		pl.allowed[name] = true
	}
	for i := range pl.files {
		pl.track[i] = meta.Layer{}
		if pl.in.Cur != nil {
			if l := pl.in.Cur.Track(i); l != nil {
				pl.track[i] = l.Clone()
			}
		}
	}
	pl.p.Paths = pl.in.Cur.PathLayers(len(files))
	if pl.in.Cur != nil {
		if pl.in.Cur.Album != nil {
			pl.album = pl.in.Cur.Album.Clone()
		}
		pl.warnings = append(pl.warnings, pl.in.Cur.Warnings...)
	}

	if in.Target.Local {
		pl.local()
	} else {
		pl.released()
	}
	pl.finish()
	return pl.p, nil
}

// RequestError is a request an existing turnip.toml already settles.
type RequestError struct{ msg string }

func (e *RequestError) Error() string { return e.msg }

// CheckKeep refuses a --keep field that is not an editable field in
// tags.fields. It returns a *RequestError.
func CheckKeep(keep, fields []string) error {
	for _, name := range keep {
		f, ok := meta.Lookup(name)
		if !ok || !f.Editable || !slices.Contains(fields, name) {
			return &RequestError{msg: fmt.Sprintf("--keep %s: not an editable field in tags.fields", name)}
		}
	}
	return nil
}

// Settled refuses a request that an existing turnip.toml settles: another
// release, a change between local and released, or --keep, which only
// seeds a new file. It returns a *RequestError.
func Settled(t Target, keep []string, cur *intent.Intent) error {
	if cur == nil {
		return nil
	}
	fail := func(format string, args ...any) error { return &RequestError{msg: fmt.Sprintf(format, args...)} }
	switch {
	case len(keep) > 0:
		return fail("--keep only seeds a new %s; this album has one, so add the values to it", intent.FileName)
	case t.Local && !cur.Local():
		return fail("%s names release %s; to make the album local from its current tags, delete %s and run turnip tag --local",
			intent.FileName, cur.Release, intent.FileName)
	case !t.Local && cur.Local():
		return fail("%s is a local album's; set mb_release in it to tag against a release", intent.FileName)
	case !t.Local && t.Release != cur.Release:
		return fail("%s names release %s; set mb_release in it (e on the change screen) to change the release",
			intent.FileName, cur.Release)
	}
	return nil
}

type planner struct {
	in      Input
	files   []intent.File
	allowed map[string]bool
	p       *Plan

	// base holds each file's release values, nil on a local album.
	base []meta.Values
	// album and track are the layers the effective fields come from.
	album meta.Layer
	track []meta.Layer
	// seeded marks local files turnip.toml has no values for, which keep
	// their own tags.
	seeded []bool
	// mapping is each file's release track ID.
	mapping []string
	// want holds the text tags each file gets.
	want     []map[string][]string
	warnings []string
}

func (pl *planner) fail(format string, args ...any) {
	pl.p.Errors = append(pl.p.Errors, fmt.Sprintf(format, args...))
}

// creating reports whether the plan creates turnip.toml.
func (pl *planner) creating() bool { return pl.in.Cur == nil }

// mapTo maps the files onto a release, failing for files that map to
// nothing and for two files that claim one release track.
func (pl *planner) mapTo(r *mb.Release) []string {
	byTrack := map[string][]string{}
	for _, f := range pl.in.Album.Files {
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
			pl.fail("%s claim the same release track; remove the duplicate or fix its MUSICBRAINZ_RELEASETRACKID",
				strings.Join(names, " and "))
		}
	}
	ids := match.Map(r, Locals(pl.in.Album))
	for i, id := range ids {
		if id == "" {
			pl.fail("%s maps to no track on the release; fix the files by hand or tag with --local", pl.in.Album.Files[i].Name)
		}
	}
	return ids
}

func (pl *planner) released() {
	r := pl.in.Release
	pl.mapping = pl.mapTo(r)
	pl.base = make([]meta.Values, len(pl.files))
	for i, id := range pl.mapping {
		pl.base[i] = meta.Values{}
		if v, ok := meta.FromRelease(r, id, pl.in.featured()); ok {
			pl.base[i] = v
		}
	}
	if pl.creating() {
		pl.keep()
		return
	}
	for _, o := range pl.redundant() {
		pl.warnings = append(pl.warnings, o+" equals MusicBrainz; delete the line")
	}
}

// keep seeds --keep's fields from the tags, as overrides: an album-level
// field equal on every track under [album], anything else under each
// track.
func (pl *planner) keep() {
	for _, name := range pl.in.Keep {
		f, _ := meta.Lookup(name)
		vals := make([][]string, len(pl.in.Album.Files))
		for i, file := range pl.in.Album.Files {
			vals[i] = file.Values[name]
		}
		shared := f.Album && !slices.ContainsFunc(vals, func(v []string) bool { return !slices.Equal(v, vals[0]) })
		if shared && len(vals) > 0 {
			if len(vals[0]) > 0 {
				pl.album[name] = slices.Clone(vals[0])
			}
			continue
		}
		for i, v := range vals {
			if len(v) > 0 {
				pl.track[i][name] = slices.Clone(v)
			}
		}
	}
}

// overrides reports whether --keep seeded any override.
func (pl *planner) overrides() bool {
	return len(pl.album) > 0 || slices.ContainsFunc(pl.track, func(l meta.Layer) bool { return len(l) > 0 })
}

// redundant describes the overrides equal to the release: a track's own
// value equal to its track's, or an [album] value equal on every track.
func (pl *planner) redundant() []string {
	var out []string
	for _, name := range pl.album.Names() {
		v := pl.album[name]
		if !slices.ContainsFunc(pl.base, func(b meta.Values) bool { return !slices.Equal(b[name], v) }) {
			out = append(out, fmt.Sprintf("[album] %s = %s", name, show(v)))
		}
	}
	for i, f := range pl.in.Album.Files {
		if e, ok := pl.in.Cur.Entry(i); !ok || e.Files[0] != i {
			continue // shared audio: described once, for its first file
		}
		for _, name := range pl.track[i].Names() {
			if slices.Equal(pl.track[i][name], pl.base[i][name]) {
				out = append(out, fmt.Sprintf("%s on %s = %s", name, f.Name, show(pl.track[i][name])))
			}
		}
	}
	return out
}

func (pl *planner) local() {
	if pl.creating() {
		d := intent.Local(pl.files, pl.localValues(), make([]string, len(pl.files)), pl.in.Fields)
		pl.album = d.Album
		for i := range pl.files {
			pl.track[i] = meta.Layer{}
		}
		for _, t := range d.Tables {
			for i, f := range pl.files {
				if f.AudioID == t.Key {
					pl.track[i] = t.Set
				}
			}
		}
	}
	for i := range pl.files {
		if len(pl.track[i]) == 0 {
			pl.seed(i)
		}
	}
}

// seed fills a local file that turnip.toml has no values for from its
// own tags, leaving out what [album] already gives it. turnip.toml is not
// written; the file keeps its tags until the user adds a table.
func (pl *planner) seed(i int) {
	vals := pl.editable(pl.in.Album.Files[i].Values)
	for _, name := range slices.Sorted(maps.Keys(vals)) {
		if v, ok := pl.album.Lookup(name); ok && slices.Equal(v, vals[name]) {
			continue
		}
		pl.track[i][name] = vals[name]
	}
	pl.seeded[i] = true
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
	for i, f := range pl.in.Album.Files {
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
		want = tags.Storable(f.Name, want)
		pl.want[i] = want
		if !tags.SameTags(textTags(f.Tags), want) {
			p.Edits = append(p.Edits, retag.For(f, tags.Change{Text: want}))
		}
	}

	switch {
	case pl.creating() && pl.in.Target.Local:
		d := intent.Local(pl.files, pl.localValues(), intent.Labels(pl.files, p.Effective), pl.in.Fields)
		p.Proposed = intent.Render(d)
		p.Intent = p.Proposed
	case pl.creating():
		d := intent.Released(pl.in.Release.ID, pl.files, intent.Labels(pl.files, p.Effective), pl.in.Fields)
		d.Album = pl.album
		for i := range d.Tables {
			for j, f := range pl.files {
				if f.AudioID == d.Tables[i].Key {
					d.Tables[i].Set = pl.track[j]
					break
				}
			}
		}
		p.Proposed = intent.Render(d)
		if pl.overrides() {
			p.Intent = p.Proposed
		}
	case pl.in.Disk == nil || !bytes.Equal(pl.in.Cur.Text, pl.in.Disk.Text):
		p.Intent = pl.in.Cur.Text
		p.Proposed = p.Intent
	default:
		p.Proposed = pl.in.Cur.Text
	}
	if !pl.creating() {
		p.Current = pl.in.Cur.Text
		p.Proposed = intent.Append(p.Proposed, pl.in.Fields, pl.untabled())
	}
	p.Created = p.Intent != nil && pl.in.Disk == nil
	if pl.in.Cur != nil {
		p.Gain, p.Art = pl.in.Cur.Gain, pl.in.Cur.Art
	}
	pl.screen()
}

// untabled are the tables Proposed offers the files turnip.toml has no
// values for, in track order: each file's own values, less what [album]
// gives. Files that share audio, which share a table, and files whose
// table is there but empty are left out.
func (pl *planner) untabled() []intent.Table {
	count := map[string]int{}
	for _, f := range pl.files {
		count[f.AudioID]++
	}
	labels := intent.Labels(pl.files, pl.p.Effective)
	var out []intent.Table
	for _, i := range meta.Order(pl.p.Effective, pl.in.Album.Names()) {
		if !pl.seeded[i] || count[pl.files[i].AudioID] > 1 {
			continue
		}
		if _, ok := pl.in.Cur.Entry(i); ok {
			continue
		}
		out = append(out, intent.Table{Key: pl.files[i].AudioID, Comment: labels[i], Set: pl.track[i]})
	}
	return out
}

// localValues are a new local album's values for turnip.toml: each file's
// editable tags.
func (pl *planner) localValues() []meta.Values {
	out := make([]meta.Values, len(pl.files))
	for i, f := range pl.in.Album.Files {
		out[i] = pl.editable(f.Values)
	}
	return out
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
