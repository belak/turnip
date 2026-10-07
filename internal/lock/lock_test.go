package lock

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"
)

func TestAcquire(t *testing.T) {
	path := Path(filepath.Join(t.TempDir(), "data", "turnip.db"))

	pid, err := Holder(path)
	assert.NoError(t, err)
	assert.Equal(t, 0, pid)

	l, err := Acquire(path)
	assert.NoError(t, err)

	_, err = Acquire(path)
	held, ok := err.(*HeldError)
	assert.True(t, ok, "%v", err)
	assert.Equal(t, os.Getpid(), held.PID)
	assert.Contains(t, held.Error(), "pid")

	pid, err = Holder(path)
	assert.NoError(t, err)
	assert.Equal(t, os.Getpid(), pid)

	assert.NoError(t, l.Release())
	l, err = Acquire(path)
	assert.NoError(t, err)
	assert.NoError(t, l.Release())
}
