// Package review renders the change screen every writing command shows
// before it writes: the changed fields grouped album-wide or per track,
// every track line with its rename and durations, removed tags, extra
// sections such as the files that move and the cover, and a summary.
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

// DurationGap is how far a file's duration may be from its release
// track's before the screen highlights it.
const DurationGap = 3 * time.Second

// Album is one album's changes.
type Album struct {
	// Header names the album: title, artist, year and country, label.
	Header string
	// From is the album directory now, To where it goes; equal when it
	// stays. A move is described in a FILES section.
	From, To string
	// Lines follow the header: the release, the source of the plan.
	Lines []string
	// Errors stop the write; Warnings do not. Both show at the top.
	Errors   []string
	Warnings []string
	Tracks   []Track
	// Sections are titled blocks after the tracks, such as the files
	// that move and the cover.
	Sections []Section
	// Notes are extra lines, such as ReplayGain to measure.
	Notes []string
}

// Section is a titled block of lines.
type Section struct {
	Title string
	Lines []string
}

// Track is one track's changes.
type Track struct {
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

// changed reports whether the tag gets a different value, which the
// screen shows in full.
func (c Change) changed() bool { return !c.Same() && !c.Removed() }

func (c Change) key() string {
	return c.Tag + "\x00" + strings.Join(c.Old, "\x01") + "\x00" + strings.Join(c.New, "\x01") + "\x00" + c.Reason + "\x00" + c.Flag
}

// Options control rendering.
type Options struct {
	// All shows unchanged fields too.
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

// Render writes the change screen for one album, ending with the summary.
func Render(b *strings.Builder, a *Album, o Options) {
	if a.Header != "" {
		b.WriteString(a.Header + "\n")
	}
	fmt.Fprintf(b, "%s/\n", a.From)
	for _, l := range a.Lines {
		b.WriteString(l + "\n")
	}
	b.WriteString("\n")
	for _, e := range a.Errors {
		b.WriteString(o.paint(red, "error: "+e) + "\n")
	}
	for _, w := range a.Warnings {
		b.WriteString(o.paint(yellow, "warning: "+w) + "\n")
	}
	if len(a.Errors)+len(a.Warnings) > 0 {
		b.WriteString("\n")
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
		b.WriteString(o.paint(bold, "ALBUM (every track)") + "\n")
		section(b, "  ", albumLines, o)
		b.WriteString("\n")
	}

	b.WriteString(o.paint(bold, "TRACKS") + "\n")
	trackLines(b, a, albumWide, removedWide, o)
	b.WriteString("\n")

	if len(removedLines) > 0 {
		b.WriteString(o.paint(bold, "REMOVED (every track)") + "\n")
		section(b, "  ", removedLines, o)
		b.WriteString("\n")
	}

	for _, sec := range a.Sections {
		b.WriteString(o.paint(bold, sec.Title) + "\n")
		for _, l := range sec.Lines {
			b.WriteString("  " + l + "\n")
		}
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
	for _, t := range a.Tracks {
		line := "  " + t.From
		if t.From != t.To {
			line += " → " + t.To
		}
		b.WriteString(line + " " + lengths(t, o) + "\n")
		var own []Change
		for _, c := range t.Changes {
			if wide[c.key()] || (c.Same() && !o.All) {
				continue
			}
			own = append(own, c)
		}
		section(b, "    ", own, o)
	}
}

// lengths is a track's duration, and its release track's when known, in
// parentheses; a gap over DurationGap is flagged.
func lengths(t Track, o Options) string {
	s := duration(t.Length)
	if t.Want > 0 {
		s += "; MusicBrainz " + duration(t.Want)
		if gap := t.Length - t.Want; gap > DurationGap || gap < -DurationGap {
			return o.paint(yellow, "("+s+" !)")
		}
	}
	return "(" + s + ")"
}

// section writes one line per change: the tag, its values, and why, with
// a note on any change too small to see.
func section(b *strings.Builder, indent string, changes []Change, o Options) {
	for _, c := range changes {
		why := c.Reason
		if c.Flag != "" {
			why = c.Flag
		}
		old, new := display(c.Old, c.changed()), display(c.New, c.changed())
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
			v = colorWords(old, ow, om, o) + " → " + colorWords(new, nw, nm, o)
			for _, p := range pairs {
				if note := codePointNote(ow[p.old].text, nw[p.new].text); note != "" {
					why += "; " + note
				}
			}
		}
		fmt.Fprintf(b, "%s%s: %s (%s)\n", indent, c.Tag, v, why)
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
		s += " …"
	}
	return s
}

func duration(d time.Duration) string {
	s := int((d + time.Second/2) / time.Second)
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}
