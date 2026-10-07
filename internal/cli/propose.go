package cli

import (
	"fmt"
	"io"
	"path/filepath"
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
			fmt.Fprintf(w, "  retag     %s: %s\n", name, changeList(tp.Changes, p.Measure))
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

// changeList summarizes a retag: + added, - removed, ~ changed. Gain tags
// are left out while analysis is pending.
func changeList(changes []apply.FieldDiff, measuring bool) string {
	var parts []string
	for _, c := range changes {
		if measuring && strings.HasPrefix(c.Tag, "REPLAYGAIN_") {
			continue
		}
		switch {
		case c.Observed == nil:
			parts = append(parts, "+"+c.Tag)
		case c.Desired == nil:
			parts = append(parts, "-"+c.Tag)
		default:
			parts = append(parts, "~"+c.Tag)
		}
	}
	if len(parts) == 0 {
		return "gain tags"
	}
	return strings.Join(parts, " ")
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
