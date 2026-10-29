package mirror

import (
	"fmt"
	"slices"
	"strings"
)

// Counts summarizes a plan per operation: files, and albums affected.
type Counts struct {
	Encode, Retag, Move, Delete int
	encodeAlbums, retagAlbums   int
	moveAlbums                  int
	// Measure counts albums whose ReplayGain is measured.
	Measure int
	// Skipped and Failed count albums left out.
	Skipped, Failed int
}

// Count counts a plan's work.
func (p *Plan) Count() Counts {
	var c Counts
	for _, a := range p.Albums {
		if a.Skip != "" {
			c.Skipped++
			continue
		}
		if len(a.Errs) > 0 {
			c.Failed++
			continue
		}
		var enc, ret, mov int
		for _, t := range a.Tracks {
			switch {
			case t.Encode:
				enc++
			case t.Retag:
				ret++
			}
			if t.Move() {
				mov++
			}
		}
		if cv := a.Cover; cv != nil {
			if cv.Write {
				enc++
			}
			if cv.Move() {
				mov++
			}
		}
		c.Encode += enc
		c.Retag += ret
		c.Move += mov
		if enc > 0 {
			c.encodeAlbums++
		}
		if ret > 0 {
			c.retagAlbums++
		}
		if mov > 0 {
			c.moveAlbums++
		}
		if a.Measure {
			c.Measure++
		}
	}
	c.Delete = len(p.Deletes)
	return c
}

// UpToDate reports whether the plan writes nothing.
func (c Counts) UpToDate() bool {
	return c.Encode+c.Retag+c.Move+c.Delete+c.Measure == 0
}

// Behind summarizes the counts on one line, for the mirror list.
func (c Counts) Behind() string {
	if c.UpToDate() {
		s := "up to date"
		if c.Skipped+c.Failed > 0 {
			s += fmt.Sprintf(" (%d albums left out)", c.Skipped+c.Failed)
		}
		return s
	}
	var parts []string
	for _, x := range []struct {
		n    int
		verb string
	}{{c.Encode, "to encode"}, {c.Retag, "to retag"}, {c.Move, "to move"}, {c.Delete, "to delete"}} {
		if x.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", x.n, x.verb))
		}
	}
	if c.Measure > 0 {
		parts = append(parts, plural(c.Measure, "album", "albums")+" to measure")
	}
	return strings.Join(parts, ", ")
}

// Render writes the mirror's screen: counts per operation with the albums
// affected, every deletion by album (or by file when it is not from the
// library), and the albums left out. all lists every file.
func (p *Plan) Render(b *strings.Builder, m Mirror, all bool) {
	c := p.Count()
	fmt.Fprintf(b, "mirror %s  →  %s\n\n", m.Name, m.Root.Path)
	row := func(op string, files, albums int) {
		if files == 0 {
			return
		}
		fmt.Fprintf(b, "  %-7s %s", op, plural(files, "file", "files"))
		if albums > 0 {
			fmt.Fprintf(b, " in %s", plural(albums, "album", "albums"))
		}
		b.WriteString("\n")
	}
	row("encode", c.Encode, c.encodeAlbums)
	row("retag", c.Retag, c.retagAlbums)
	row("move", c.Move, c.moveAlbums)
	row("delete", c.Delete, 0)
	if c.Measure > 0 {
		fmt.Fprintf(b, "  %-7s ReplayGain for %s\n", "measure", plural(c.Measure, "album", "albums"))
	}
	if c.UpToDate() {
		b.WriteString("  up to date\n")
	}

	if len(p.Deletes) > 0 {
		b.WriteString("\nDELETE\n")
		byAlbum := map[string][]*Delete{}
		var albums []string
		for _, d := range p.Deletes {
			if d.Album == "" && d.Row == nil {
				fmt.Fprintf(b, "  %s  (%s)\n", d.Path, d.Reason)
				continue
			}
			key := d.Album
			if key == "" {
				key = dirOf(d.Path) + "/"
			}
			if _, ok := byAlbum[key]; !ok {
				albums = append(albums, key)
			}
			byAlbum[key] = append(byAlbum[key], d)
		}
		slices.Sort(albums)
		for _, al := range albums {
			ds := byAlbum[al]
			fmt.Fprintf(b, "  %s  (%s, %s)\n", al, plural(len(ds), "file", "files"), ds[0].Reason)
			if all {
				for _, d := range ds {
					fmt.Fprintf(b, "      %s\n", d.Path)
				}
			}
		}
	}

	if all {
		for _, a := range p.Albums {
			var lines []string
			for _, t := range a.Tracks {
				switch {
				case t.Encode:
					lines = append(lines, fmt.Sprintf("encode  %s  (%s)", t.To, t.Reason))
				case t.Retag:
					lines = append(lines, "retag   "+t.To)
				}
				if t.Move() {
					lines = append(lines, fmt.Sprintf("move    %s  →  %s", t.From, t.To))
				}
			}
			if cv := a.Cover; cv != nil && cv.Write {
				lines = append(lines, "encode  "+cv.To)
			}
			if len(lines) == 0 {
				continue
			}
			fmt.Fprintf(b, "\n%s/\n", a.Album.Path)
			for _, l := range lines {
				b.WriteString("  " + l + "\n")
			}
		}
	}

	var out []string
	for _, a := range p.Albums {
		switch {
		case a.Skip != "":
			out = append(out, fmt.Sprintf("  %s/: %s", a.Album.Path, a.Skip))
		case len(a.Errs) > 0:
			out = append(out, fmt.Sprintf("  %s/: %s", a.Album.Path, strings.Join(a.Errs, "; ")))
		}
	}
	if len(out) > 0 {
		b.WriteString("\nLEFT OUT\n" + strings.Join(out, "\n") + "\n")
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
