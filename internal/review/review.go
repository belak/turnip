// Package review renders the change screen every fix shows before it
// writes: per album, the changed fields grouped album-wide or per track,
// every track line with its rename and durations, removed tags, and a
// summary.
package review

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Reasons a change is made.
const (
	ReasonMB       = "MB"
	ReasonOverride = "override"
	ReasonPath     = "path"
	ReasonRemoved  = "not in library"
	ReasonDerived  = "derived"
	ReasonGain     = "gain"
	ReasonArt      = "art"
)

// LostFlag marks a removed tag the library has no value for.
const LostFlag = "! no MusicBrainz value; lost unless kept (e)"

// LostUneditableFlag is LostFlag for a field edit cannot set (lyrics).
const LostUneditableFlag = "! no MusicBrainz value; lost"

// DurationGap is how far a file's duration may be from its release
// track's before the screen highlights it.
const DurationGap = 3 * time.Second

// diffTags get a word-level diff under their values.
var diffTags = []string{"TITLE", "ARTIST", "ALBUMARTIST", "ALBUM", "COMPOSER"}

// Album is one album's changes.
type Album struct {
	// Header names the album: title, artist, year and country, label.
	Header string
	Files  int
	// From is the album directory now, To where it goes; equal when it
	// stays.
	From, To string
	// Missing marks an album whose files are gone.
	Missing bool
	Tracks  []Track
	// Notes are extra lines, such as ReplayGain to measure.
	Notes []string
}

// Track is one track's changes.
type Track struct {
	// Pos is the track's position: "3", or "2-3" on a multi-disc album.
	Pos      string
	From, To string
	Length   time.Duration
	// Want is the release track's length, 0 when there is none.
	Want    time.Duration
	Changes []Change
}

// Change is one tag on one track. Old equal to New is an unchanged tag,
// shown only with every field.
type Change struct {
	Tag      string
	Old, New []string
	Reason   string
	// Flag replaces the reason for a removed tag that loses a value.
	Flag string
}

// Same reports whether the tag is unchanged.
func (c Change) Same() bool { return slices.Equal(c.Old, c.New) }

// Removed reports whether the tag goes away.
func (c Change) Removed() bool { return len(c.New) == 0 && len(c.Old) > 0 }

func (c Change) key() string {
	return c.Tag + "\x00" + strings.Join(c.Old, "\x01") + "\x00" + strings.Join(c.New, "\x01") + "\x00" + c.Reason + "\x00" + c.Flag
}

// HasChanges reports whether applying the album changes anything.
func (a *Album) HasChanges() bool {
	if a.Missing || a.From != a.To || len(a.Notes) > 0 {
		return true
	}
	for _, t := range a.Tracks {
		if t.From != t.To {
			return true
		}
		for _, c := range t.Changes {
			if !c.Same() {
				return true
			}
		}
	}
	return false
}

// Options control rendering.
type Options struct {
	// All shows unchanged fields too.
	All bool
	// Color adds ANSI colors: red removed, green added, yellow changed.
	Color bool
}

// ANSI colors.
const (
	red    = "31"
	green  = "32"
	yellow = "33"
)

func (o Options) paint(color, s string) string {
	if !o.Color || s == "" {
		return s
	}
	return "\x1b[" + color + "m" + s + "\x1b[0m"
}

// Render writes the change screen for one album, ending with the summary.
func Render(b *strings.Builder, a *Album, o Options) {
	header := a.Header
	if a.Files > 0 {
		right := fmt.Sprintf("%d files → %d tracks", a.Files, len(a.Tracks))
		header += strings.Repeat(" ", max(3, 78-width(header)-width(right))) + right
	}
	b.WriteString(header + "\n")
	if a.From != a.To {
		fmt.Fprintf(b, "%s/  →  %s/\n", a.From, a.To)
	} else {
		fmt.Fprintf(b, "%s/\n", a.From)
	}
	b.WriteString("\n")

	if a.Missing {
		fmt.Fprintf(b, "%s  %s/ and its %d tracks are gone; apply drops the album from the library\n\n",
			o.paint(red, "MISSING"), a.From, len(a.Tracks))
		fmt.Fprintf(b, "missing · %d tracks dropped\n", len(a.Tracks))
		return
	}

	albumWide, removedWide := groups(a)

	var albumLines []Change
	var removedLines []Change
	for _, c := range albumWide {
		if c.Same() && !o.All {
			continue
		}
		albumLines = append(albumLines, c)
	}
	removedLines = append(removedLines, removedWide...)
	if len(albumLines) > 0 {
		b.WriteString("ALBUM (every track)\n")
		section(b, "  ", albumLines, o)
		b.WriteString("\n")
	}

	b.WriteString("TRACKS\n")
	trackLines(b, a, albumWide, removedWide, o)
	b.WriteString("\n")

	if len(removedLines) > 0 {
		b.WriteString("REMOVED (every track)\n")
		section(b, "  ", removedLines, o)
		b.WriteString("\n")
	}

	for _, n := range a.Notes {
		b.WriteString(n + "\n")
	}
	if len(a.Notes) > 0 {
		b.WriteString("\n")
	}
	b.WriteString(summary(a, albumWide, removedWide) + "\n")
}

// groups finds the changes equal on every track: album-wide changes
// (including unchanged fields) and album-wide removals.
func groups(a *Album) (albumWide, removedWide []Change) {
	if len(a.Tracks) == 0 {
		return nil, nil
	}
	counts := map[string]int{}
	for _, t := range a.Tracks {
		for _, c := range t.Changes {
			counts[c.key()]++
		}
	}
	for _, c := range a.Tracks[0].Changes {
		if counts[c.key()] != len(a.Tracks) {
			continue
		}
		if c.Removed() {
			removedWide = append(removedWide, c)
		} else {
			albumWide = append(albumWide, c)
		}
	}
	return albumWide, removedWide
}

func trackLines(b *strings.Builder, a *Album, albumWide, removedWide []Change, o Options) {
	wide := map[string]bool{}
	for _, c := range append(slices.Clone(albumWide), removedWide...) {
		wide[c.key()] = true
	}
	posW, fromW := 0, 0
	for _, t := range a.Tracks {
		posW = max(posW, width(t.Pos))
		if t.From != t.To {
			fromW = max(fromW, width(t.From))
		}
	}
	for _, t := range a.Tracks {
		line := "  " + pad(t.Pos, posW) + "  "
		if t.From != t.To {
			line += pad(t.From, fromW) + "  →  " + t.To
		} else {
			line += t.From
		}
		dur := duration(t.Length)
		if t.Want > 0 {
			dur += " / " + duration(t.Want)
			if gap := t.Length - t.Want; gap > DurationGap || gap < -DurationGap {
				dur = o.paint(yellow, dur+" !")
			}
		}
		line += strings.Repeat(" ", max(2, 70-width(line))) + dur
		b.WriteString(line + "\n")

		var own []Change
		for _, c := range t.Changes {
			if wide[c.key()] || (c.Same() && !o.All) {
				continue
			}
			own = append(own, c)
		}
		section(b, "     "+strings.Repeat(" ", posW-1), own, o)
	}
}

// section writes aligned change lines: tag, old value, arrow or plus, new
// value, and reason, with a word-diff line and a code-point note under
// the tags that get them.
func section(b *strings.Builder, indent string, changes []Change, o Options) {
	tagW, oldW, newW := 0, 0, 0
	for _, c := range changes {
		tagW = max(tagW, width(c.Tag))
		old, new := values(c)
		oldW = max(oldW, min(width(old), 40))
		if !c.Removed() {
			newW = max(newW, min(width(new), 40))
		}
	}
	for _, c := range changes {
		old, new := values(c)
		prefix := indent + pad(c.Tag, tagW) + "  "
		reason := c.Reason
		if c.Flag != "" {
			reason = c.Flag
		}

		if c.Removed() {
			fmt.Fprintf(b, "%s%s  %s\n", prefix, o.paint(red, old)+strings.Repeat(" ", max(0, oldW-width(old))), reason)
			continue
		}
		if c.Same() {
			fmt.Fprintf(b, "%s%s  =  %s  %s\n", prefix, pad(old, oldW), pad(old, newW), reason)
			continue
		}

		oldWords, newWords := words(old), words(new)
		oldMarks, newMarks, pairs := wordDiff(oldWords, newWords)
		arrow := "→"
		if old == "" {
			arrow = "+"
		}
		oldCol := width(prefix)
		newCol := oldCol + max(width(old), oldW) + 5
		fmt.Fprintf(b, "%s%s  %s  %s  %s\n", prefix,
			colorWords(old, oldWords, oldMarks, o)+strings.Repeat(" ", max(0, oldW-width(old))),
			arrow,
			colorWords(new, newWords, newMarks, o)+strings.Repeat(" ", max(0, newW-width(new))),
			reason)

		if slices.Contains(diffTags, c.Tag) && old != "" && hasMarks(oldMarks, newMarks) {
			var m strings.Builder
			markLine(&m, oldCol, oldWords, oldMarks)
			cur := utf8.RuneCountInString(m.String())
			var n strings.Builder
			markLine(&n, newCol-cur, newWords, newMarks)
			m.WriteString(n.String())
			b.WriteString(strings.TrimRight(m.String(), " ") + "\n")
		}
		for _, p := range pairs {
			at, note := codePointNote(oldWords[p.old].text, newWords[p.new].text)
			if at >= 0 {
				col := oldCol + oldWords[p.old].start + at
				fmt.Fprintf(b, "%s^ %s\n", strings.Repeat(" ", col), note)
			}
		}
	}
}

func hasMarks(a, b []rune) bool {
	for _, m := range append(slices.Clone(a), b...) {
		if m != same {
			return true
		}
	}
	return false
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

func summary(a *Album, albumWide, removedWide []Change) string {
	parts := []string{plural(len(a.Tracks), "track", "tracks")}
	renamed, titles, artists := 0, 0, 0
	removedTags := map[string]bool{}
	for _, c := range removedWide {
		removedTags[c.Tag] = true
	}
	for _, t := range a.Tracks {
		if t.From != t.To {
			renamed++
		}
		for _, c := range t.Changes {
			switch {
			case c.Same():
			case c.Removed():
				removedTags[c.Tag] = true
			case c.Tag == "TITLE":
				titles++
			case c.Tag == "ARTIST":
				artists++
			}
		}
	}
	albumFields := 0
	for _, c := range albumWide {
		if !c.Same() {
			albumFields++
		}
	}
	if a.From != a.To {
		parts = append(parts, "album moved")
	}
	if renamed > 0 {
		parts = append(parts, fmt.Sprintf("%d renamed", renamed))
	}
	if albumFields > 0 {
		parts = append(parts, plural(albumFields, "album field", "album fields"))
	}
	if titles > 0 {
		parts = append(parts, plural(titles, "title rewritten", "titles rewritten"))
	}
	if artists > 0 {
		parts = append(parts, plural(artists, "artist rewritten", "artists rewritten"))
	}
	if len(removedTags) > 0 {
		parts = append(parts, plural(len(removedTags), "tag removed", "tags removed"))
	}
	return strings.Join(parts, " · ")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// maxValue is how many characters of a value the screen shows.
const maxValue = 60

// values returns a change's old and new values as shown: on one line, and
// when too long, cut to a window that keeps the difference in view.
func values(c Change) (old, new string) {
	old, new = flatten(c.Old), flatten(c.New)
	if c.Same() {
		r := []rune(old)
		old = clip(r, 0, len(r))
		return old, old
	}
	o, n := []rune(old), []rune(new)
	if len(o) <= maxValue && len(n) <= maxValue {
		return old, new
	}

	// Find the differing runs between the common prefix and suffix, then
	// spend the room left on context around them.
	p := 0
	for p < len(o) && p < len(n) && o[p] == n[p] {
		p++
	}
	s := 0
	for s < len(o)-p && s < len(n)-p && o[len(o)-1-s] == n[len(n)-1-s] {
		s++
	}
	room := max(0, maxValue-max(len(o), len(n))+p+s)
	after := min(s, room-min(p, room/2))
	start := p - min(p, room-after)
	return clip(o, start, len(o)-s+after), clip(n, start, len(n)-s+after)
}

// flatten joins a tag's values with "; " and shows line breaks as \n and
// \r, so a difference on a later line stays visible.
func flatten(vals []string) string {
	s := strings.Join(vals, "; ")
	return strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(s)
}

// clip returns r[start:end], at most maxValue characters, with an
// ellipsis on each side that was cut.
func clip(r []rune, start, end int) string {
	end = min(end, start+maxValue)
	s := string(r[start:end])
	if start > 0 {
		s = "… " + s
	}
	if end < len(r) {
		s += " …"
	}
	return s
}

func duration(d time.Duration) string {
	s := int((d + time.Second/2) / time.Second)
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func width(s string) int { return utf8.RuneCountInString(s) }

func pad(s string, w int) string {
	return s + strings.Repeat(" ", max(0, w-width(s)))
}
