package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/belak/turnip/internal/apply"
)

// printPlan writes an album's proposal. Every catalogued file gets a line
// when it changes; unchanged files are counted, or with everyFile listed.
func printPlan(w io.Writer, p *apply.Plan, everyFile bool) {
	printPlanWith(w, p, everyFile, nil)
}

// printPlanWith writes a proposal with extra lines after its heading.
func printPlanWith(w io.Writer, p *apply.Plan, everyFile bool, extra []string) {
	m := p.Desired.Meta
	year := ""
	if m.Year != 0 {
		year = fmt.Sprintf(" (%d)", m.Year)
	}
	source := "as-is"
	if p.Album.Row.Matched == 1 {
		source = "mb:" + p.Album.Row.MbAlbumid
	}
	fmt.Fprintf(w, "== %s\n   %s%s, %s, %s\n", dash(p.Album.Dir()), dash(m.Album), year, dash(m.AlbumArtist), source)
	for _, line := range extra {
		fmt.Fprintf(w, "  %s\n", line)
	}

	unchanged := 0
	var retags []trackChanges
	for _, tp := range p.Tracks {
		name := filepath.Base(tp.From)
		switch {
		case tp.Conflict != nil:
			fmt.Fprintf(w, "  conflict  %s: edited outside Turnip\n", name)
			for _, fd := range tp.Conflict {
				fmt.Fprintf(w, "            %s: file %s, last written %s, desired %s\n",
					fd.Tag, values(fd.Observed), values(fd.Applied), values(fd.Desired))
			}
		case tp.Retag:
			retags = append(retags, trackChanges{Name: name, Changes: tp.Changes})
		case tp.Record:
			fmt.Fprintf(w, "  record    %s: already matches\n", name)
		case everyFile:
			fmt.Fprintf(w, "  keep      %s: already matches\n", name)
		default:
			if !tp.Move() {
				unchanged++
			}
		}
		if tp.Move() && tp.To != "" {
			fmt.Fprintf(w, "  move      %s\n            -> %s\n", tp.From, tp.To)
		}
	}
	printTagChanges(w, "retag", retags, len(p.Tracks), p.Measure)
	if unchanged > 0 {
		fmt.Fprintf(w, "  unchanged %d track(s)\n", unchanged)
	}
	if p.Measure {
		fmt.Fprintf(w, "  measure   ReplayGain for %d track(s); replaces existing gain tags\n", len(p.Tracks))
	}

	if c := p.Cover; c != nil {
		switch {
		case c.Rewrite:
			fmt.Fprintf(w, "  cover     %s: rewritten by the art policy\n", c.From)
		case p.Album.PendingCover != nil:
			fmt.Fprintf(w, "  cover     extracted from embedded art: %s\n", c.From)
		}
		if c.Move() {
			fmt.Fprintf(w, "  cover     %s -> %s\n", c.From, c.To)
		}
	}
	for _, s := range p.Sidecars {
		switch {
		case s.Drop:
		case s.Move():
			fmt.Fprintf(w, "  %-9s %s -> %s\n", s.Kind, s.From, s.To)
		}
	}
	for _, n := range p.Notes {
		fmt.Fprintf(w, "  note      %s\n", n)
	}
	for _, b := range p.Blockers {
		fmt.Fprintf(w, "  blocked   %s\n", b)
	}
}

// trackChanges is one file's tag changes, for printTagChanges.
type trackChanges struct {
	Name    string
	Changes []apply.FieldDiff
}

// maxValueGroups is how many different changes to one tag are listed before
// they are summarized by count.
const maxValueGroups = 4

// printTagChanges writes tag changes grouped by tag and change, so a
// change shared by many files is one line: + added, - removed, ~ changed,
// each with its values. total is the album's track count. Gain tags are
// left out while analysis is pending.
func printTagChanges(w io.Writer, label string, tracks []trackChanges, total int, measuring bool) {
	type group struct {
		old, new []string
		names    []string
	}
	var tags []string
	byTag := map[string][]*group{}
	for _, t := range tracks {
		for _, c := range t.Changes {
			if measuring && strings.HasPrefix(c.Tag, "REPLAYGAIN_") {
				continue
			}
			groups, seen := byTag[c.Tag]
			if !seen {
				tags = append(tags, c.Tag)
			}
			var g *group
			for _, cand := range groups {
				if slices.Equal(cand.old, c.Observed) && slices.Equal(cand.new, c.Desired) {
					g = cand
					break
				}
			}
			if g == nil {
				g = &group{old: c.Observed, new: c.Desired}
				byTag[c.Tag] = append(groups, g)
			}
			g.names = append(g.names, t.Name)
		}
	}
	slices.Sort(tags)

	for _, tag := range tags {
		groups := byTag[tag]
		if len(groups) > maxValueGroups {
			n := 0
			for _, g := range groups {
				n += len(g.names)
			}
			fmt.Fprintf(w, "  %-9s %s: %d different values on %s\n", label, tag, len(groups), trackCount(n, total))
			continue
		}
		for _, g := range groups {
			var change string
			switch {
			case g.old == nil:
				change = "+" + tag + " " + values(g.new)
			case g.new == nil:
				change = "-" + tag + " " + values(g.old)
			default:
				change = "~" + tag + " " + values(g.old) + " -> " + values(g.new)
			}
			fmt.Fprintf(w, "  %-9s %s  (%s)\n", label, change, trackList(g.names, total))
		}
	}
}

func trackCount(n, total int) string {
	if n == total {
		return fmt.Sprintf("all %d track(s)", total)
	}
	return fmt.Sprintf("%d of %d track(s)", n, total)
}

// trackList names the files in a group, or counts them when many.
func trackList(names []string, total int) string {
	if len(names) == total && total > 1 || len(names) > 3 {
		return trackCount(len(names), total)
	}
	return strings.Join(names, ", ")
}

func values(vs []string) string {
	if len(vs) == 0 {
		return "(none)"
	}
	return cell(fmt.Sprintf("%q", strings.Join(vs, "; ")))
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// maxCell bounds the width of a value in tables.
const maxCell = 60

// cell flattens and truncates a value for display.
func cell(s string) string {
	s = strings.NewReplacer("\r\n", `\n`, "\n", `\n`, "\t", `\t`).Replace(s)
	if r := []rune(s); len(r) > maxCell {
		return string(r[:maxCell-1]) + "…"
	}
	return s
}
