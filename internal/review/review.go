// Package review renders the change screen every writing command shows
// before it writes. By default it shows what the decision rests on: how
// the durations fit the release, the changed fields grouped album-wide or
// per track, every track line with its rename, the values dropped, extra
// sections such as the files that move and the cover, and a summary.
// Bookkeeping tags are counted in one line, and other spellings of a
// field are left out; Options.All shows every tag.
package review

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Reasons a change is made.
const (
	ReasonMB       = "MB"
	ReasonOverride = "override"
	ReasonLocal    = "local"
	ReasonRemoved  = "removed"
	ReasonGain     = "gain"
	ReasonArt      = "art"
)

// LostFlag marks a removed tag whose value nothing replaces.
const LostFlag = "nothing replaces it; keep it with e or --keep"

// Album is one album's changes.
type Album struct {
	// Header names the album: title, artist, year and country, label.
	Header string
	// From is the album directory now, To where it goes; equal when it
	// stays. A move is described in a step.
	From, To string
	// Lines follow the header: the release, the source of the plan.
	Lines []string
	// Errors stop the write; Warnings do not. Both show at the top.
	Errors   []string
	Warnings []string
	Tracks   []Track
	// Tolerance is how far a track's duration may be from its release
	// track's before the screen flags it.
	Tolerance time.Duration
	// Sections are titled blocks after the tracks, such as the cover.
	Sections []Section
	// Steps are what applying the plan does, in order, named as the
	// progress display names them.
	Steps []Step
	// ListUnchanged also lists the album-wide tags that stay as they are
	// ("ALBUM: = Title"), and each track's title and, when it differs from
	// the album artist, its artist, so an import shows what the album will
	// hold.
	ListUnchanged bool
}

// listed reports whether the default screen shows an album-wide change on
// its own line: one that is shown, or with ListUnchanged a value that stays
// and is not bookkeeping, nor an artist that is the album artist.
func (a *Album) listed(c Change) bool {
	return c.shown() || (a.ListUnchanged && c.Same() && len(c.New) > 0 && !c.Detail && !c.Spelling &&
		!sameAsAlbumArtist(a.Tracks[0], c))
}

// trackListed reports whether, with ListUnchanged, a track's own line
// lists a tag that stays: its title, and its artist when that differs
// from the album artist.
func (a *Album) trackListed(t Track, c Change) bool {
	if !a.ListUnchanged || !c.Same() || len(c.New) == 0 {
		return false
	}
	return c.Tag == "TITLE" || (c.Tag == "ARTIST" && !sameAsAlbumArtist(t, c))
}

// sameAsAlbumArtist reports whether c is the track's artist and equals
// its album artist.
func sameAsAlbumArtist(t Track, c Change) bool {
	if c.Tag != "ARTIST" {
		return false
	}
	return slices.ContainsFunc(t.Changes, func(o Change) bool {
		return o.Tag == "ALBUMARTIST" && slices.Equal(o.New, c.New)
	})
}

// Step is one thing applying a plan does: a one-word phase, such as
// "write", what it acts on, and lines under it.
type Step struct {
	Phase, Action string
	Lines         []string
}

// Section is a titled block of lines.
type Section struct {
	Title string
	Lines []string
}

// ArtSection is art's section title, in its screen and fix's.
const ArtSection = "ART"

// Track is one track's changes.
type Track struct {
	From, To string
	// Format marks a lossy track ("MP3"); "" for a FLAC.
	Format string
	Length time.Duration
	// Want is the release track's length, 0 when there is none.
	Want    time.Duration
	Changes []Change
}

// changed reports whether the track is renamed or any of its tags change.
func (t Track) changed() bool {
	return t.From != t.To || slices.ContainsFunc(t.Changes, func(c Change) bool { return !c.Same() })
}

// Change is one tag on one track. Old equal to New is an unchanged tag,
// shown only with every field.
type Change struct {
	Tag      string
	Old, New []string
	// OldTag, when set, is the other spelling Old was read from.
	OldTag string
	Reason string
	// Flag replaces the reason for a removed tag that loses a value.
	Flag string
	// Detail marks a bookkeeping tag (IDs, sort names, totals), counted
	// in one line unless every tag is shown.
	Detail bool
	// Spelling marks the removal of another spelling of a field that is
	// written under its main tag, shown only with every tag.
	Spelling bool
}

// Same reports whether the tag is unchanged.
func (c Change) Same() bool { return slices.Equal(c.Old, c.New) }

// Removed reports whether the tag goes away.
func (c Change) Removed() bool { return len(c.New) == 0 && len(c.Old) > 0 }

// changed reports whether the tag gets a different value, which the
// screen shows in full.
func (c Change) changed() bool { return !c.Same() && !c.Removed() }

// shown reports whether the default screen shows the change on its own
// line: a changed or added value of a field that is not bookkeeping, or a
// removal the stage on screen decides on, such as a picture art drops.
func (c Change) shown() bool {
	return !c.Same() && !c.Detail && !c.Spelling && (!c.Removed() || c.Reason != ReasonRemoved)
}

// lost reports whether the change drops a value nothing replaces.
func (c Change) lost() bool { return c.Removed() && c.Flag != "" }

// dropped reports whether tag removes a tag it does not write, without
// losing a value turnip.toml could keep.
func (c Change) dropped() bool { return c.Removed() && c.Reason == ReasonRemoved && c.Flag == "" }

func (c Change) key() string {
	return c.Tag + "\x00" + strings.Join(c.Old, "\x01") + "\x00" + strings.Join(c.New, "\x01") + "\x00" +
		c.OldTag + "\x00" + c.Reason + "\x00" + c.Flag
}

// quiet are the reasons the screen leaves unsaid: where most values come
// from, or what the stage on screen writes anyway.
var quiet = map[string]bool{ReasonMB: true, ReasonLocal: true, ReasonGain: true, ReasonArt: true}

// Options control rendering.
type Options struct {
	// All shows every tag: unchanged ones, bookkeeping, other spellings,
	// removals in place, and every track's durations.
	All bool
	// Color adds ANSI colors: red removed, green added, yellow changed.
	Color bool
}

// ANSI colors, and bold for section titles.
const (
	red    = "31"
	green  = "32"
	yellow = "33"
	bold   = "1"
)

func (o Options) paint(color, s string) string {
	if !o.Color || s == "" {
		return s
	}
	return "\x1b[" + color + "m" + s + "\x1b[0m"
}

// Warning formats one warning line.
func (o Options) Warning(w string) string { return o.paint(yellow, "warning: "+w) }

// Render writes the change screen for one album, ending with the summary.
func Render(b *strings.Builder, a *Album, o Options) {
	if a.Header != "" {
		b.WriteString(a.Header + "\n")
	}
	fmt.Fprintf(b, "%s/\n", a.From)
	for _, l := range a.Lines {
		b.WriteString(l + "\n")
	}
	if l := fit(a, o); l != "" {
		b.WriteString(l + "\n")
	}
	b.WriteString("\n")
	for _, e := range a.Errors {
		b.WriteString(o.paint(red, "error: "+e) + "\n")
	}
	for _, w := range a.Warnings {
		b.WriteString(o.Warning(w) + "\n")
	}
	if len(a.Errors)+len(a.Warnings) > 0 {
		b.WriteString("\n")
	}

	wide := everyTrack(a)
	var albumLines []Change
	for _, c := range wide {
		if o.All || a.listed(c) {
			albumLines = append(albumLines, c)
		}
	}
	if len(albumLines) > 0 {
		b.WriteString(o.paint(bold, "ALBUM (every track)") + "\n")
		section(b, "  ", albumLines, o)
		b.WriteString("\n")
	}

	b.WriteString(o.paint(bold, "TRACKS") + "\n")
	trackLines(b, a, wide, o)
	b.WriteString("\n")

	if !o.All {
		if lines := dropped(a, o); len(lines) > 0 {
			b.WriteString(o.paint(bold, "DROPPED") + "\n")
			for _, l := range lines {
				b.WriteString("  " + l + "\n")
			}
			b.WriteString("\n")
		}
	}
	for _, sec := range a.Sections {
		b.WriteString(o.paint(bold, sec.Title) + "\n")
		for _, l := range sec.Lines {
			b.WriteString("  " + l + "\n")
		}
		b.WriteString("\n")
	}
	if len(a.Steps) > 0 {
		b.WriteString(o.paint(bold, "STEPS") + "\n")
		for _, st := range a.Steps {
			fmt.Fprintf(b, "  %-8s  %s\n", st.Phase, st.Action)
			for _, l := range st.Lines {
				fmt.Fprintf(b, "  %8s  %s\n", "", l)
			}
		}
		b.WriteString("\n")
	}
	b.WriteString(summary(a, wide) + "\n")
}

// everyTrack finds the changes equal on every track, unchanged fields
// and removals included. A single track's changes are its own.
func everyTrack(a *Album) []Change {
	if len(a.Tracks) < 2 {
		return nil
	}
	counts := map[string]int{}
	for _, t := range a.Tracks {
		for _, c := range t.Changes {
			counts[c.key()]++
		}
	}
	var out []Change
	for _, c := range a.Tracks[0].Changes {
		if counts[c.key()] == len(a.Tracks) {
			out = append(out, c)
		}
	}
	return out
}

// trackLines writes every track: its name and rename, its durations when
// they are off or every tag is shown, and its own changes. When other
// tracks change, a track that changes in no way says so.
func trackLines(b *strings.Builder, a *Album, every []Change, o Options) {
	wide := map[string]bool{}
	for _, c := range every {
		wide[c.key()] = true
	}
	any := slices.ContainsFunc(a.Tracks, Track.changed)
	for _, t := range a.Tracks {
		line := "  " + t.From
		if t.From != t.To {
			line += " -> " + t.To
		}
		if t.Format != "" {
			line += " (" + t.Format + ")"
		}
		var own []Change
		for _, c := range t.Changes {
			// A one-track album has no album-wide lines, so its unchanged
			// tags are listed here.
			if !wide[c.key()] && (o.All || c.shown() || a.trackListed(t, c) || (len(a.Tracks) == 1 && a.listed(c))) {
				own = append(own, c)
			}
		}
		if l := lengths(t, a.Tolerance, o); l != "" {
			line += " " + l
		}
		if any && !t.changed() {
			line += " (unchanged)"
		}
		b.WriteString(line + "\n")
		section(b, "    ", own, o)
	}
}

// fit is a line on how the tracks' durations fit their release tracks':
// that they fit, or how many are off by more than a.Tolerance with the
// largest and total gaps, and how many the release has no length for. It
// is empty without a release.
func fit(a *Album, o Options) string {
	var largest, total time.Duration
	off, unknown, known := 0, 0, 0
	for _, t := range a.Tracks {
		if t.Want == 0 {
			unknown++
			continue
		}
		known++
		gap := (t.Length - t.Want).Abs()
		largest, total = max(largest, gap), total+gap
		if gap > a.Tolerance {
			off++
		}
	}
	if known == 0 {
		return ""
	}
	s := "durations: fit the release"
	if off > 0 {
		s = o.paint(yellow, fmt.Sprintf("durations: %s off by more than %v (largest gap %s, %s in total)",
			plural(off, "track", "tracks"), a.Tolerance, gap(largest), gap(total)))
	}
	if unknown > 0 {
		s += fmt.Sprintf("; no length on the release for %s", plural(unknown, "track", "tracks"))
	}
	return s
}

// dropped describes the tags that go: values nothing replaces, by tag,
// with the value when every track had the same one, then the names of the
// other tags removed. Other spellings of written fields are left out.
func dropped(a *Album, o Options) []string {
	type lost struct {
		tracks int
		value  string
	}
	var order []string
	byTag := map[string]*lost{}
	var names []string
	for _, t := range a.Tracks {
		for _, c := range t.Changes {
			switch {
			case c.lost():
				l, ok := byTag[c.Tag]
				if !ok {
					l = &lost{value: display(c.Old, false)}
					byTag[c.Tag] = l
					order = append(order, c.Tag)
				}
				l.tracks++
				if l.value != display(c.Old, false) {
					l.value = ""
				}
			case c.dropped():
				for _, tag := range strings.Split(c.Tag, ", ") {
					if !slices.Contains(names, tag) {
						names = append(names, tag)
					}
				}
			}
		}
	}
	var out []string
	for _, tag := range order {
		l := byTag[tag]
		where := "on " + plural(l.tracks, "track", "tracks")
		switch {
		case l.tracks == len(a.Tracks) && l.value != "":
			where = o.paint(red, l.value)
		case l.tracks == len(a.Tracks):
			where = "on every track"
		}
		out = append(out, tag+": "+where)
	}
	switch len(out) {
	case 0:
	case 1:
		out = append(out, "  (nothing replaces it; keep with e or --keep)")
	default:
		out = append(out, "  (nothing replaces them; keep with e or --keep)")
	}
	if len(names) > 0 {
		out = append(out, "also removed: "+strings.Join(names, ", "))
	}
	return out
}

// TextParts names what the text tags written to the files hold, for a
// write step: "tags" when a value the screen shows changes or goes, "ids"
// when bookkeeping tags (IDs, sort names, totals) change.
func TextParts(tracks []Track) []string {
	var parts []string
	tags, ids := false, false
	for _, t := range tracks {
		for _, c := range t.Changes {
			switch {
			case c.Same():
			case c.Detail && !c.Removed():
				ids = true
			default:
				tags = true
			}
		}
	}
	if tags {
		parts = append(parts, "tags")
	}
	if ids {
		parts = append(parts, "ids")
	}
	return parts
}

// lengths is a track's duration, and its release track's when known, in
// parentheses, flagged when the gap is over tolerance. Only a flagged one
// is shown unless every tag is.
func lengths(t Track, tolerance time.Duration, o Options) string {
	s := duration(t.Length)
	if t.Want > 0 {
		s += "; MusicBrainz " + duration(t.Want)
		if (t.Length - t.Want).Abs() > tolerance {
			return o.paint(yellow, "("+s+" !)")
		}
	}
	if !o.All {
		return ""
	}
	return "(" + s + ")"
}

// section writes one line per change: the tag, its values, and why, with
// a note on any change too small to see.
func section(b *strings.Builder, indent string, changes []Change, o Options) {
	for _, c := range changes {
		why := c.Reason
		if quiet[why] {
			why = ""
		}
		if c.Flag != "" {
			why = c.Flag
		}
		if c.Removed() && why == "" {
			why = ReasonRemoved
		}
		old, new := display(c.Old, c.changed()), display(c.New, c.changed())
		if c.OldTag != "" && old != "" {
			old += " (" + c.OldTag + ")"
		}
		var v string
		switch {
		case c.Removed():
			v = o.paint(red, old)
		case c.Same():
			v = "= " + old
		case old == "":
			v = "+ " + o.paint(green, new)
		default:
			ow, nw := words(old), words(new)
			om, nm, pairs := wordDiff(ow, nw)
			v = colorWords(old, ow, om, o) + " -> " + colorWords(new, nw, nm, o)
			for _, p := range pairs {
				if note := codePointNote(ow[p.old].text, nw[p.new].text); note != "" {
					why = strings.TrimPrefix(why+"; "+note, "; ")
				}
			}
		}
		if why != "" {
			v += " (" + why + ")"
		}
		fmt.Fprintf(b, "%s%s: %s\n", indent, c.Tag, v)
	}
}

// colorWords paints the marked words of s.
func colorWords(s string, ws []word, marks []rune, o Options) string {
	if !o.Color {
		return s
	}
	var b strings.Builder
	pos := 0
	for i, w := range ws {
		b.WriteString(s[pos:w.off])
		switch marks[i] {
		case changed:
			b.WriteString(o.paint(yellow, w.text))
		case removed:
			b.WriteString(o.paint(red, w.text))
		case added:
			b.WriteString(o.paint(green, w.text))
		default:
			b.WriteString(w.text)
		}
		pos = w.off + len(w.text)
	}
	b.WriteString(s[pos:])
	return b.String()
}

// Summary is the screen's last line: the tracks, the moves, the changed
// values (an album-wide one once), and the tags that go.
func Summary(a *Album) string { return summary(a, everyTrack(a)) }

// summary counts what the screen shows: the tracks, the moves, the
// changed values (an album-wide one once), and the tags that go.
func summary(a *Album, every []Change) string {
	parts := []string{plural(len(a.Tracks), "track", "tracks")}
	wide := map[string]bool{}
	changes := 0
	for _, c := range every {
		wide[c.key()] = true
		if c.shown() {
			changes++
		}
	}
	renamed := 0
	lost, removed := map[string]bool{}, map[string]bool{}
	for _, t := range a.Tracks {
		if t.From != t.To {
			renamed++
		}
		for _, c := range t.Changes {
			switch {
			case c.lost():
				lost[c.Tag] = true
			case c.dropped():
				removed[c.Tag] = true
			case c.shown() && !wide[c.key()]:
				changes++
			}
		}
	}
	if a.From != a.To {
		parts = append(parts, "album moved")
	}
	if renamed > 0 {
		parts = append(parts, fmt.Sprintf("%d renamed", renamed))
	}
	if changes > 0 {
		parts = append(parts, plural(changes, "value changed", "values changed"))
	}
	if len(lost) > 0 {
		parts = append(parts, plural(len(lost), "value dropped", "values dropped"))
	}
	if len(removed) > 0 {
		parts = append(parts, plural(len(removed), "tag removed", "tags removed"))
	}
	return strings.Join(parts, ", ")
}

// List is a section's labelled list, one item to a line under the label,
// for names too long or many to join on one line.
func List(label string, items []string) []string {
	out := []string{label + ":"}
	for _, it := range items {
		out = append(out, "  "+it)
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// maxValue is how many characters of a value the screen shows.
const maxValue = 60

// display formats a tag's values on one line, joined with "; ". A changed
// value is shown in full, with line breaks as \n, so the difference is
// always in view; an unchanged or removed one is cut to its first line and
// maxValue characters.
func display(vals []string, changed bool) string {
	s := strings.Join(vals, "; ")
	if changed {
		return strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(s)
	}
	cut := false
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s, cut = strings.TrimRight(s[:i], "\r"), true
	}
	if r := []rune(s); len(r) > maxValue {
		s, cut = string(r[:maxValue]), true
	}
	if cut {
		s += " ..."
	}
	return s
}

// gap formats a difference in durations: seconds under a minute, else
// as a duration.
func gap(d time.Duration) string {
	if d < time.Minute-time.Second/2 {
		return fmt.Sprintf("%ds", int((d+time.Second/2)/time.Second))
	}
	return duration(d)
}

func duration(d time.Duration) string {
	s := int((d + time.Second/2) / time.Second)
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}
