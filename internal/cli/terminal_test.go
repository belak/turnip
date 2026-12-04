package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
)

func TestIsTerminal(t *testing.T) {
	devNull, err := os.Open(os.DevNull)
	assert.NoError(t, err)
	t.Cleanup(func() { _ = devNull.Close() })
	assert.False(t, isTerminal(devNull), "a character device is not a terminal")

	file, err := os.Create(filepath.Join(t.TempDir(), "file"))
	assert.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	assert.False(t, isTerminal(file))

	r, w, err := os.Pipe()
	assert.NoError(t, err)
	t.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})
	assert.False(t, isTerminal(r))
}
