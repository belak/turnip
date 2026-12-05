package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
)

func TestDoctor(t *testing.T) {
	e := newEnv(t)
	code, out, stderr := e.cmd(t, "doctor")
	assert.Equal(t, exitOK, code, stderr)
	assert.Contains(t, squash(out), "helper flac")
	assert.Contains(t, squash(out), "helper lame")
	assert.Contains(t, squash(out), "ok library "+e.root+" marked")

	player := filepath.Join(e.dir, "player")
	e.writeConfig(t, "[mirrors.default]\nroot = \""+player+"\"\n")
	code, out, _ = e.cmd(t, "doctor")
	assert.Equal(t, exitOK, code, out)
	assert.Contains(t, squash(out), "info mirror default "+player+" not a directory; not mounted?")
	assert.NoError(t, os.Mkdir(player, 0o755))
	code, out, _ = e.cmd(t, "doctor")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, squash(out), "FAIL mirror default "+player+" no .turnip-mirror; turnip mirror --init --mirror default marks it")

	e.writeConfig(t, "[helpers]\nrsgain = \"/nonexistent/rsgain\"\n")
	code, out, _ = e.cmd(t, "doctor")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, squash(out), "FAIL helper rsgain")

	e.writeConfig(t, "[nope]\n")
	code, _, _ = e.cmd(t, "doctor")
	assert.Equal(t, exitUsage, code)
}
