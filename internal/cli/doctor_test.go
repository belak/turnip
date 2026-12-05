package cli

import (
	"testing"

	"github.com/alecthomas/assert/v2"
)

func TestDoctor(t *testing.T) {
	e := newEnv(t)
	code, out, stderr := e.cmd(t, "doctor")
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, squash(out), "helper flac")
	assert.Contains(t, squash(out), "helper lame")

	e.writeConfig(t, "[helpers]\nrsgain = \"/nonexistent/rsgain\"\n")
	code, out, _ = e.cmd(t, "doctor")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, squash(out), "FAIL helper rsgain")

	e.writeConfig(t, "[nope]\n")
	code, _, _ = e.cmd(t, "doctor")
	assert.Equal(t, exitUsage, code)
}
