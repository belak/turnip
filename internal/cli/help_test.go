package cli

import (
	"testing"

	"github.com/alecthomas/assert/v2"
)

// TestHelp checks that commandGroups lists every subcommand once, so the
// root help leaves none out, and that only the root help is grouped.
func TestHelp(t *testing.T) {
	seen := map[string]int{}
	for _, g := range commandGroups {
		for _, name := range g.names {
			seen[name]++
		}
	}
	subs := (&app{}).rootCommand().Subcommands
	for _, c := range subs {
		assert.Equal(t, 1, seen[c.Name], "%s in commandGroups", c.Name)
	}
	assert.Equal(t, len(subs), len(seen), "commandGroups names only subcommands")

	e := newEnv(t)
	code, out, stderr := e.cmd(t, "--help")
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, out, "EVERYDAY\n  import     bring a new rip")
	assert.Contains(t, out, "BUILDING BLOCKS\n  tag   art   gain   compress   rename\n")
	assert.NotContains(t, out, "SUBCOMMANDS")

	code, out, _ = e.cmd(t, "tag", "--help")
	assert.Equal(t, exitOK, code)
	assert.NotContains(t, out, "BUILDING BLOCKS")
}
