// Package editdoc generates the TOML document turnip edit opens in the
// editor and turns the saved document into pin changes.
package editdoc

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/meta"
)

const header = `# turnip edit: change a value to pin it. Remove a name from ` + "`pinned`" + ` to
# return to the upstream value (MusicBrainz, or the import tags of an as-is
# album). Add a name to ` + "`pinned`" + ` to pin its current value. Set a value
# to "" to pin it empty (tag removed). Deleting a line changes nothing.
# Lines starting with # are ignored.
`

// errorPrefix starts each error comment put at the top of a reopened
// document.
const errorPrefix = "# error: "

var dateRe = regexp.MustCompile(`^\d{4}(-(0[1-9]|1[0-2])(-(0[1-9]|[12]\d|3[01]))?)?$`)

// Doc is a generated edit document and what it was generated from.
type Doc struct {
	Text   string
	albums map[string]*block
}

// block is one album or track as generated.
type block struct {
	album *catalog.Album
	track *catalog.Track // nil for the album block
	label string
	scope meta.Scope
	// values holds each editable field's desired value in pin form.
	values map[string]string
	// upstream holds each editable field's value without pins.
	upstream map[string]string
	// readOnly holds the read-only lines as generated, in canonical form.
	readOnly map[string]string
	pinned   map[string]bool
	tracks   map[string]*block
}

// Change is one pin change.
type Change struct {
	Album *catalog.Album
	// Track is nil for an album field.
	Track *catalog.Track
	Field string
	// Unpin removes the pin, returning the field to Upstream.
	Unpin bool
	// Old is the desired value before the change; New the value after.
	Old, New string
}

// Edit is the pin changes for one album.
type Edit struct {
	Album   *catalog.Album
	Changes []Change
	Pins    []dbq.Pin
	Unpins  []dbq.Pin
}

// Result is what a saved document changes.
type Result struct {
	// Edits lists albums with changes, in document order.
	Edits []*Edit
	// Warnings are changes that were ignored, such as read-only lines.
	Warnings []string
}

// Empty reports whether the document changes nothing.
func (r *Result) Empty() bool { return len(r.Edits) == 0 }

// AlbumID and TrackID are the identifiers written in the document.
func AlbumID(a *catalog.Album) string { return "a" + strconv.FormatInt(a.Row.ID, 10) }

// TrackID returns a track's document identifier.
func TrackID(t *catalog.Track) string { return "t" + strconv.FormatInt(t.Row.ID, 10) }

// Generate writes the document for albums: every editable field with its
// desired value, the pinned names, and each pinned field's upstream value
// as a comment.
func Generate(albums []*catalog.Album) *Doc {
	d := &Doc{albums: map[string]*block{}}
	var b strings.Builder
	b.WriteString(header)
	for _, a := range albums {
		desired, _ := catalog.Meta(a)
		bare := *a
		bare.Pins = nil
		upstream, _ := catalog.Meta(&bare)

		ab := &block{
			album: a, label: "album " + AlbumID(a), scope: meta.AlbumScope,
			values: map[string]string{}, upstream: map[string]string{}, readOnly: map[string]string{},
			pinned: map[string]bool{}, tracks: map[string]*block{},
		}
		d.albums[AlbumID(a)] = ab
		for _, p := range a.Pins {
			if !p.TrackID.Valid {
				ab.pinned[p.Field] = true
			}
		}

		fmt.Fprintf(&b, "\n[[album]]\n# %s\n", a.Dir())
		fmt.Fprintf(&b, "id = %s  # read-only\n", quote(AlbumID(a)))
		ab.readOnly["id"] = AlbumID(a)
		for _, f := range meta.ScopeFields(meta.AlbumScope) {
			if v := desired.Value(f.Name); isReadOnlyLine(f) && v != "" {
				writeReadOnly(&b, "", f, readOnlyValues(desired.Value(f.Name), f))
				ab.readOnly[f.Name] = v
			}
		}
		writePinned(&b, "", ab.pinned)
		for _, f := range editable(meta.AlbumScope) {
			ab.values[f.Name] = desired.Value(f.Name)
			ab.upstream[f.Name] = upstream.Value(f.Name)
			writeField(&b, "", f, ab.values[f.Name], ab.upstream[f.Name], ab.pinned[f.Name])
		}

		for i, t := range a.Tracks {
			tb := &block{
				album: a, track: t, scope: meta.TrackScope,
				label:  fmt.Sprintf("album %s, track %s (%s)", AlbumID(a), TrackID(t), filepath.Base(t.Row.Path)),
				values: map[string]string{}, upstream: map[string]string{}, readOnly: map[string]string{},
				pinned: map[string]bool{},
			}
			ab.tracks[TrackID(t)] = tb
			for _, p := range a.Pins {
				if p.TrackID.Valid && p.TrackID.Int64 == t.Row.ID {
					tb.pinned[p.Field] = true
				}
			}
			dt, ut := desired.Tracks[i], upstream.Tracks[i]
			fmt.Fprintf(&b, "\n  [[album.track]]\n  # %s\n", filepath.Base(t.Row.Path))
			fmt.Fprintf(&b, "  id = %s  # read-only\n", quote(TrackID(t)))
			tb.readOnly["id"] = TrackID(t)
			for _, f := range meta.ScopeFields(meta.TrackScope) {
				if v := dt.Value(f.Name); isReadOnlyLine(f) && v != "" {
					writeReadOnly(&b, "  ", f, readOnlyValues(v, f))
					tb.readOnly[f.Name] = v
				}
			}
			writePinned(&b, "  ", tb.pinned)
			for _, f := range editable(meta.TrackScope) {
				tb.values[f.Name] = dt.Value(f.Name)
				tb.upstream[f.Name] = ut.Value(f.Name)
				writeField(&b, "  ", f, tb.values[f.Name], tb.upstream[f.Name], tb.pinned[f.Name])
			}
		}
	}
	d.Text = b.String()
	return d
}

// isReadOnlyLine reports whether a field is shown as a read-only line:
// the MusicBrainz identifiers. Derived fields are left out.
func isReadOnlyLine(f meta.Field) bool {
	return f.Type == meta.MBID || f.Type == meta.MBIDList
}

func readOnlyValues(v string, f meta.Field) []string {
	if f.Type == meta.MBIDList {
		return strings.Split(v, "; ")
	}
	return []string{v}
}

func editable(scope meta.Scope) []meta.Field {
	var out []meta.Field
	for _, f := range meta.ScopeFields(scope) {
		if f.Editable {
			out = append(out, f)
		}
	}
	return out
}

func writeReadOnly(b *strings.Builder, indent string, f meta.Field, vs []string) {
	if f.Type == meta.MBIDList {
		quoted := make([]string, len(vs))
		for i, v := range vs {
			quoted[i] = quote(v)
		}
		fmt.Fprintf(b, "%s%s = [%s]  # read-only\n", indent, f.Name, strings.Join(quoted, ", "))
		return
	}
	fmt.Fprintf(b, "%s%s = %s  # read-only\n", indent, f.Name, quote(vs[0]))
}

func writePinned(b *strings.Builder, indent string, pinned map[string]bool) {
	var names []string
	for name := range pinned {
		names = append(names, quote(name))
	}
	slices.Sort(names)
	fmt.Fprintf(b, "%spinned = [%s]\n", indent, strings.Join(names, ", "))
}

func writeField(b *strings.Builder, indent string, f meta.Field, v, upstream string, pinned bool) {
	fmt.Fprintf(b, "%s%s = %s\n", indent, f.Name, encode(f, v))
	if pinned {
		up := encode(f, upstream)
		if f.Type == meta.String || f.Type == meta.Date {
			up = quoteLine(upstream, false)
		}
		fmt.Fprintf(b, "%s# upstream: %s\n", indent, up)
	}
}

// encode writes a value in pin form as a TOML value of the field's type.
// Absent numbers are written as "".
func encode(f meta.Field, v string) string {
	switch f.Type {
	case meta.Int:
		if v == "" {
			return `""`
		}
		return v
	case meta.Bool:
		return strconv.FormatBool(meta.ParseBool(v))
	default:
		return quote(v)
	}
}

// quote writes a TOML string: a basic string, or a multi-line basic string
// for values with newlines.
func quote(s string) string {
	return quoteLine(s, strings.Contains(s, "\n"))
}

func quoteLine(s string, multi bool) string {
	var b strings.Builder
	if multi {
		b.WriteString("\"\"\"\n")
	} else {
		b.WriteByte('"')
	}
	for _, r := range s {
		switch {
		case r == '\n' && multi:
			b.WriteByte('\n')
		case r == '\n':
			b.WriteString(`\n`)
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\r':
			b.WriteString(`\r`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	if multi {
		b.WriteString(`"""`)
	} else {
		b.WriteByte('"')
	}
	return b.String()
}

// Reopen returns a saved document with errs as comments at the top,
// replacing the errors of an earlier attempt. With no errors it only
// removes the old ones.
func Reopen(text string, errs []error) string {
	lines := strings.SplitAfter(text, "\n")
	for len(lines) > 0 && strings.HasPrefix(lines[0], errorPrefix) {
		lines = lines[1:]
	}
	if len(lines) > 0 && lines[0] == "#\n" {
		lines = lines[1:]
	}
	var b strings.Builder
	for _, err := range errs {
		for _, line := range strings.Split(err.Error(), "\n") {
			b.WriteString(errorPrefix + line + "\n")
		}
	}
	if len(errs) > 0 {
		b.WriteString("#\n")
	}
	b.WriteString(strings.Join(lines, ""))
	return b.String()
}

// Parse compares a saved document with the generated one and returns the
// pin changes. Validation errors are returned together; the document is
// then not applied.
func (d *Doc) Parse(text string) (*Result, []error) {
	var doc map[string]any
	if err := toml.Unmarshal([]byte(text), &doc); err != nil {
		if de, ok := errors.AsType[*toml.DecodeError](err); ok {
			row, col := de.Position()
			return nil, []error{fmt.Errorf("line %d, column %d: %s", row, col, de.Error())}
		}
		return nil, []error{err}
	}

	p := &parser{doc: d, res: &Result{}}
	for key, v := range doc {
		if key != "album" {
			p.errorf("unknown top-level key %q; only [[album]] tables are allowed", key)
			continue
		}
		tables, ok := tableList(v)
		if !ok {
			p.errorf("album must be [[album]] tables")
			continue
		}
		for _, t := range tables {
			p.album(t)
		}
	}
	if len(p.errs) > 0 {
		return nil, p.errs
	}
	return p.res, nil
}

func tableList(v any) ([]map[string]any, bool) {
	list, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		t, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		out = append(out, t)
	}
	return out, true
}

type parser struct {
	doc      *Doc
	res      *Result
	errs     []error
	seen     map[string]bool
	byAlbum  map[int64]*Edit
	seenTrks map[string]bool
}

func (p *parser) errorf(format string, args ...any) {
	p.errs = append(p.errs, fmt.Errorf(format, args...))
}

func (p *parser) album(t map[string]any) {
	id, _ := t["id"].(string)
	ab, ok := p.doc.albums[id]
	switch {
	case t["id"] == nil:
		p.errorf("an [[album]] has no id; ids are read-only and identify the album")
		return
	case !ok:
		p.errorf("unknown album id %s; ids are read-only and identify the album", value(t["id"]))
		return
	}
	if p.seen == nil {
		p.seen, p.seenTrks, p.byAlbum = map[string]bool{}, map[string]bool{}, map[int64]*Edit{}
	}
	if p.seen[id] {
		p.errorf("album %s appears twice", id)
		return
	}
	p.seen[id] = true

	var tracks []map[string]any
	for key, v := range t {
		if key == "track" {
			var ok bool
			if tracks, ok = tableList(v); !ok {
				p.errorf("%s: track must be [[album.track]] tables", ab.label)
			}
		}
	}
	p.fields(ab, t)
	for _, tt := range tracks {
		p.track(ab, tt)
	}
}

func (p *parser) track(ab *block, t map[string]any) {
	id, _ := t["id"].(string)
	tb, ok := ab.tracks[id]
	switch {
	case t["id"] == nil:
		p.errorf("%s: an [[album.track]] has no id; ids are read-only and identify the track", ab.label)
		return
	case !ok:
		p.errorf("%s: unknown track id %s; ids are read-only and identify the track", ab.label, value(t["id"]))
		return
	case p.seenTrks[id]:
		p.errorf("%s: track %s appears twice", ab.label, id)
		return
	}
	p.seenTrks[id] = true
	p.fields(tb, t)
}

// fields compares one album or track table with its generated block.
func (p *parser) fields(b *block, t map[string]any) {
	saved := map[string]string{}
	keys := slices.Sorted(maps.Keys(t))
	for _, key := range keys {
		v := t[key]
		switch key {
		case "id", "pinned":
			continue
		case "track":
			if b.scope == meta.AlbumScope {
				continue
			}
		}
		f, ok := meta.Lookup(key)
		switch {
		case !ok:
			p.errorf("%s: unknown field %q", b.label, key)
		case f.Scope != b.scope && f.Scope == meta.AlbumScope:
			p.errorf("%s: %s is an album field; set it in the [[album]] table so every track keeps the same value", b.label, key)
		case f.Scope != b.scope:
			p.errorf("%s: %s is a track field; set it in each [[album.track]] table", b.label, key)
		case !f.Editable:
			if canonical(v) != b.readOnly[key] {
				p.res.Warnings = append(p.res.Warnings, fmt.Sprintf("%s: %s is read-only; change ignored", b.label, key))
			}
		default:
			s, err := parseValue(f, v)
			if err != nil {
				p.errorf("%s: %s: %v", b.label, key, err)
				continue
			}
			saved[key] = s
		}
	}

	pinned := b.pinned
	if raw, ok := t["pinned"]; ok {
		names, err := p.pinnedNames(b, raw)
		if err != nil {
			p.errs = append(p.errs, err)
			return
		}
		pinned = names
	}

	for _, f := range editable(b.scope) {
		v, present := saved[f.Name]
		changed := present && v != b.values[f.Name]
		was, now := b.pinned[f.Name], pinned[f.Name]
		switch {
		case was && !now && changed:
			p.errorf("%s: %s: change the value or unpin, not both", b.label, f.Name)
		case was && !now:
			p.change(b, Change{Field: f.Name, Unpin: true, Old: b.values[f.Name], New: b.upstream[f.Name]})
		case changed || (!was && now):
			if !present {
				v = b.values[f.Name]
			}
			if v == "" && f.Required {
				p.errorf("%s: %s is required; it cannot be empty", b.label, f.Name)
				continue
			}
			if changed && f.Type == meta.Date && v != "" && !dateRe.MatchString(v) {
				p.errorf("%s: %s: %q is not a date (YYYY, YYYY-MM, or YYYY-MM-DD)", b.label, f.Name, v)
				continue
			}
			p.change(b, Change{Field: f.Name, Old: b.values[f.Name], New: v})
		}
	}
}

func (p *parser) pinnedNames(b *block, raw any) (map[string]bool, error) {
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: pinned must be a list of field names", b.label)
	}
	out := map[string]bool{}
	var errs []error
	for _, item := range list {
		name, ok := item.(string)
		if !ok {
			errs = append(errs, fmt.Errorf("%s: pinned must be a list of field names", b.label))
			continue
		}
		f, known := meta.Lookup(name)
		switch {
		case !known:
			errs = append(errs, fmt.Errorf("%s: pinned: unknown field %q", b.label, name))
		case f.Scope != b.scope || !f.Editable:
			errs = append(errs, fmt.Errorf("%s: pinned: %s cannot be pinned on %s", b.label, name, article(b.scope)))
		default:
			out[name] = true
		}
	}
	return out, errors.Join(errs...)
}

func article(s meta.Scope) string {
	if s == meta.AlbumScope {
		return "an album"
	}
	return "a track"
}

func (p *parser) change(b *block, c Change) {
	c.Album, c.Track = b.album, b.track
	e := p.byAlbum[b.album.Row.ID]
	if e == nil {
		e = &Edit{Album: b.album}
		p.byAlbum[b.album.Row.ID] = e
		p.res.Edits = append(p.res.Edits, e)
	}
	e.Changes = append(e.Changes, c)
	pin := dbq.Pin{AlbumID: b.album.Row.ID, Field: c.Field, Value: c.New}
	if b.track != nil {
		pin.TrackID = sql.NullInt64{Int64: b.track.Row.ID, Valid: true}
	}
	if c.Unpin {
		pin.Value = ""
		e.Unpins = append(e.Unpins, pin)
		return
	}
	e.Pins = append(e.Pins, pin)
}

// parseValue reads a saved value of a field's type into pin form. "" means
// absent for optional numbers and flags.
func parseValue(f meta.Field, v any) (string, error) {
	switch f.Type {
	case meta.Int:
		switch x := v.(type) {
		case int64:
			if x < 1 {
				return "", errors.New(`must be a whole number from 1, or "" for none`)
			}
			return strconv.FormatInt(x, 10), nil
		case string:
			if x == "" {
				return "", nil
			}
		}
		return "", fmt.Errorf(`must be a whole number, not %s`, value(v))
	case meta.Bool:
		switch x := v.(type) {
		case bool:
			return strconv.FormatBool(x), nil
		case string:
			if x == "" {
				return "false", nil
			}
		}
		return "", fmt.Errorf("must be true or false, not %s", value(v))
	default:
		s, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("must be a quoted string, not %s", value(v))
		}
		return s, nil
	}
}

// canonical formats a read-only value as the catalog displays it.
func canonical(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = canonical(item)
		}
		return strings.Join(parts, "; ")
	default:
		return fmt.Sprintf("\x00%v", v)
	}
}

// value describes a saved value in an error.
func value(v any) string {
	switch x := v.(type) {
	case string:
		return strconv.Quote(x)
	case nil:
		return "nothing"
	default:
		return fmt.Sprintf("%v", x)
	}
}
