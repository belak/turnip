package tag

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strconv"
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
// *intent.Error, and so is a request turnip.toml already answers: another
// release, --local, or --keep, which only seed a new file. Problems with
// the album itself (a file that maps to no track, a required field with
// no value) are in Plan.Errors, and the plan still has a screen and a
// proposed turnip.toml to edit.
//
// turnip writes turnip.toml only when it creates it, with a table for
// every track. After that the file is the user's: it is written only as
// the user saved it in the editor.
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
		if err := Settled(in.Target, in.Keep, cur); err != nil {
			return nil, err
		}
	}
	if !in.Target.Local && in.Release == nil {
		return nil, fmt.Errorf("release %s is needed to plan", in.Target.Release)
	}

	pl.p = &Plan{Dir: pl.a.Dir, Target: in.Target, Release: in.Release}
	pl.track = make([]meta.Layer, len(pl.files))
	pl.seeded = make([]bool, len(pl.files))
	for i := range pl.files {
		pl.track[i] = meta.Layer{}
		if pl.cur != nil {
			if l := pl.cur.Track(i); l != nil {
				pl.track[i] = l.Clone()
			}
		}
	}
	pl.album = meta.Layer{}
	if pl.cur != nil {
		if pl.cur.Album != nil {
			pl.album = pl.cur.Album.Clone()
		}
		pl.warnings = append(pl.warnings, pl.cur.Warnings...)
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
	a       *inspect.Album
	cur     *intent.Intent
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
func (pl *planner) creating() bool { return pl.cur == nil }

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
		vals := make([][]string, len(pl.a.Files))
		for i, file := range pl.a.Files {
			vals[i] = file.Values[name]
		}
		shared := f.Album && !slices.ContainsFunc(vals, func(v []string) bool { return !meta.Equal(v, vals[0]) })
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

// redundant describes the overrides equal to the release: a track's own
// value equal to its track's, or an [album] value equal on every track.
func (pl *planner) redundant() []string {
	var out []string
	for _, name := range pl.album.Names() {
		v := pl.album[name]
		if !slices.ContainsFunc(pl.base, func(b meta.Values) bool { return !meta.Equal(b[name], v) }) {
			out = append(out, fmt.Sprintf("[album] %s = %s", name, show(v)))
		}
	}
	for i, f := range pl.a.Files {
		if e, ok := pl.cur.Entry(i); !ok || e.Files[0] != i {
			continue // shared audio: described once, for its first file
		}
		for _, name := range pl.track[i].Names() {
			if meta.Equal(pl.track[i][name], pl.base[i][name]) {
				out = append(out, fmt.Sprintf("%s on %s = %s", name, f.Name, show(pl.track[i][name])))
			}
		}
	}
	return out
}

func (pl *planner) local() {
	if pl.creating() {
		values := make([]meta.Values, len(pl.files))
		for i, f := range pl.a.Files {
			values[i] = pl.editable(f.Values)
		}
		d := intent.Local(pl.files, values, make([]string, len(values)), pl.in.Fields)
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
	vals := pl.editable(pl.a.Files[i].Values)
	for _, name := range slices.Sorted(maps.Keys(vals)) {
		if v, ok := pl.album.Lookup(name); ok && meta.Equal(v, vals[name]) {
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

// comments name each file's track after its table heading: "3. Title", or
// "1-3. Title" on a multi-disc album, from values aligned with the files.
func (pl *planner) comments(values []meta.Values) []string {
	discs := 0
	for _, v := range values {
		discs = max(discs, v.Int("disc"))
	}
	out := make([]string, len(values))
	for i, v := range values {
		label := v.Get("title")
		if label == "" {
			label = pl.files[i].Name
		}
		if v.Has("number") {
			pos := strconv.Itoa(v.Int("number"))
			if discs > 1 {
				pos = strconv.Itoa(v.Int("disc")) + "-" + pos
			}
			label = pos + ". " + label
		}
		out[i] = label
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

	switch {
	case pl.creating() && pl.in.Target.Local:
		d := intent.Local(pl.files, pl.localValues(), pl.comments(p.Effective), pl.in.Fields)
		p.Intent = intent.Render(d)
	case pl.creating():
		d := intent.Released(pl.in.Release.ID, pl.files, pl.comments(p.Effective), pl.in.Fields)
		d.Album = pl.album
		for i := range d.Tables {
			for j, f := range pl.files {
				if f.AudioID == d.Tables[i].Key {
					d.Tables[i].Set = pl.track[j]
					break
				}
			}
		}
		p.Intent = intent.Render(d)
	case !bytes.Equal(pl.in.Text, pl.in.Disk):
		p.Intent = pl.in.Text
	}
	p.Proposed = p.Intent
	if p.Intent == nil {
		p.Proposed = pl.in.Text
	}
	if pl.cur != nil {
		p.Gain, p.Art = pl.cur.Gain, pl.cur.Art
	}
	if pl.in.Raw != nil && pl.in.Release != nil {
		p.CacheID, p.CacheRaw = pl.in.Release.ID, pl.in.Raw
	}
	pl.screen()
}

// localValues are a new local album's values for turnip.toml: each file's
// editable tags.
func (pl *planner) localValues() []meta.Values {
	out := make([]meta.Values, len(pl.files))
	for i, f := range pl.a.Files {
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
