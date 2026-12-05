package cli

import (
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"
)

func TestProgress(t *testing.T) {
	t.Run("off a terminal, one line a step", func(t *testing.T) {
		var b strings.Builder
		p := &progress{w: &b}
		p.Step("copy", "2 files", 2)
		p.Item("a.flac")
		p.Item("b.flac")
		p.Step("move", "album", 0)
		p.end(true)
		assert.Equal(t, "\n[  OK  ]  copy      2 files\n[  OK  ]  move      album\n", b.String())
	})

	t.Run("a failed step names the item it stopped at", func(t *testing.T) {
		var b strings.Builder
		p := &progress{w: &b}
		p.Step("write", "3 files", 3)
		p.Item("01.flac")
		p.Item("02.flac")
		p.end(false)
		assert.Equal(t, "\n[FAILED]  write     2/3  02.flac\n", b.String())
	})

	t.Run("no blank line above the steps when nothing came before", func(t *testing.T) {
		var b strings.Builder
		a := &app{stderr: &b}
		assert.NoError(t, a.withFirstProgress(func(p *progress) error {
			p.Step("read", "1 album", 1)
			return nil
		}))
		assert.Equal(t, "[  OK  ]  read      1 album\n\n", b.String())
	})

	t.Run("a blank line after the steps, none without them", func(t *testing.T) {
		var b strings.Builder
		a := &app{stderr: &b}
		assert.NoError(t, a.withProgress(func(p *progress) error {
			p.Step("move", "album", 0)
			return nil
		}))
		assert.Equal(t, "\n[  OK  ]  move      album\n\n", b.String())

		b.Reset()
		assert.NoError(t, a.withProgress(func(*progress) error { return nil }))
		assert.Equal(t, "", b.String())
	})

	t.Run("with color, the status word, a light grey phase, and a bold action", func(t *testing.T) {
		var b strings.Builder
		p := &progress{w: &b, color: true}
		p.Step("copy", "2 files", 0)
		p.end(true)
		assert.Equal(t, "\n[  \x1b[32mOK\x1b[0m  ]  \x1b[37mcopy\x1b[0m      \x1b[1m2 files\x1b[0m\n", b.String())
	})

	t.Run("the live line is cut to the terminal", func(t *testing.T) {
		var b strings.Builder
		p := &progress{w: &b, live: true, width: 27}
		p.Step("write", "1 file", 1)
		p.Item("a very long file name.flac")
		lines := strings.Split(b.String(), "\r\x1b[K")
		assert.Equal(t, "[ .... ]  write     1/1  a", lines[len(lines)-1], "26 columns, one short of the width")
	})
}
