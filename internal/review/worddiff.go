package review

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Word-diff marks.
const (
	same    = ' '
	changed = '~'
	removed = '-'
	added   = '+'
)

// word is one word of a value and where it starts: start in runes, off in
// bytes.
type word struct {
	text  string
	start int
	off   int
}

func words(s string) []word {
	var out []word
	col := 0
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == ' ' {
			i += n
			col++
			continue
		}
		j, c := i, col
		for j < len(s) {
			r, n := utf8.DecodeRuneInString(s[j:])
			if r == ' ' {
				break
			}
			j += n
			c++
		}
		out = append(out, word{text: s[i:j], start: col, off: i})
		col, i = c, j
	}
	return out
}

// pair is a changed word: old and new, by index.
type pair struct{ old, new int }

// wordDiff aligns two values word by word. It returns a mark per old word
// (same, changed, or removed) and per new word (same, changed, or added),
// and the changed pairs. A run of removed words next to a run of added
// words pairs up as changed, in order.
func wordDiff(old, new []word) (oldMarks, newMarks []rune, pairs []pair) {
	n, m := len(old), len(new)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if old[i].text == new[j].text {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}

	oldMarks, newMarks = make([]rune, n), make([]rune, m)
	var dels, ins []int
	flush := func() {
		k := min(len(dels), len(ins))
		for x := range k {
			oldMarks[dels[x]], newMarks[ins[x]] = changed, changed
			pairs = append(pairs, pair{dels[x], ins[x]})
		}
		for _, d := range dels[k:] {
			oldMarks[d] = removed
		}
		for _, a := range ins[k:] {
			newMarks[a] = added
		}
		dels, ins = dels[:0], ins[:0]
	}
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && old[i].text == new[j].text:
			flush()
			oldMarks[i], newMarks[j] = same, same
			i++
			j++
		case j < m && (i == n || lcs[i][j+1] >= lcs[i+1][j]):
			ins = append(ins, j)
			j++
		default:
			dels = append(dels, i)
			i++
		}
	}
	flush()
	return oldMarks, newMarks, pairs
}

// markLine draws the marks under a value's words, offset by col.
func markLine(b *strings.Builder, col int, ws []word, marks []rune) {
	pos := 0
	for i, w := range ws {
		if marks[i] == same {
			continue
		}
		at := col + w.start
		b.WriteString(strings.Repeat(" ", max(0, at-pos)))
		n := utf8.RuneCountInString(w.text)
		b.WriteString(strings.Repeat(string(marks[i]), n))
		pos = at + n
	}
}

// codePointNote names the first differing character of a changed word
// when the difference is hard to see: a non-ASCII, space-like, or
// invisible character on either side. It returns the rune offset of the
// difference in the old word, or -1 when no note is needed.
func codePointNote(old, new string) (int, string) {
	or, nr := []rune(old), []rune(new)
	i := 0
	for i < len(or) && i < len(nr) && or[i] == nr[i] {
		i++
	}
	// Trim the common suffix to find the differing runs.
	oe, ne := len(or), len(nr)
	for oe > i && ne > i && or[oe-1] == nr[ne-1] {
		oe--
		ne--
	}
	od, nd := or[i:oe], nr[i:ne]
	// A long difference is visible as it is; the note is for the small,
	// easily missed ones.
	if (!subtle(od) && !subtle(nd)) || len(od) > 3 || len(nd) > 3 {
		return -1, ""
	}
	switch {
	case len(od) == 0:
		return i, describe(nd) + " added"
	case len(nd) == 0:
		return i, describe(od) + " removed"
	default:
		return i, describe(od) + " becomes " + describe(nd)
	}
}

func subtle(rs []rune) bool {
	for _, r := range rs {
		if r > unicode.MaxASCII || !unicode.IsGraphic(r) || unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func describe(rs []rune) string {
	var parts []string
	for _, r := range rs {
		if unicode.IsGraphic(r) && !unicode.IsSpace(r) && !unicode.Is(unicode.Mn, r) {
			parts = append(parts, fmt.Sprintf("%c U+%04X", r, r))
		} else {
			parts = append(parts, fmt.Sprintf("U+%04X", r))
		}
	}
	return strings.Join(parts, " ")
}
