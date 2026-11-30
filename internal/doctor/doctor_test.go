package doctor_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/doctor"
)

func fakeHelper(t *testing.T, dir, name, output string) {
	t.Helper()
	script := "#!/bin/sh\nprintf '%b' '" + output + "'\n"
	assert.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755))
}

func TestHelper(t *testing.T) {
	dir := t.TempDir()
	fakeHelper(t, dir, "rsgain", `\033[1;32mrsgain\033[0m 3.8 - using:\n  libebur128 1.2.6\n`)
	fakeHelper(t, dir, "quiet", `no digits here\n`)
	assert.NoError(t, os.WriteFile(filepath.Join(dir, "flac"), []byte("#!/bin/sh\nexit 3\n"), 0o755))
	t.Setenv("PATH", dir)

	tests := []struct {
		name   string
		bin    string
		status doctor.Status
		detail string
	}{
		{"ansi version", "rsgain", doctor.OK, "3.8 " + filepath.Join(dir, "rsgain")},
		{"no version", "quiet", doctor.OK, "unknown version " + filepath.Join(dir, "quiet")},
		{"by path", filepath.Join(dir, "rsgain"), doctor.OK, "3.8 " + filepath.Join(dir, "rsgain")},
		{"failing", "flac", doctor.Fail, "exit status 3"},
		{"missing", "sox", doctor.Fail, "sox not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := doctor.Helper(context.Background(), "x", tt.bin)
			assert.Equal(t, tt.status, c.Status)
			assert.Contains(t, c.Detail, tt.detail)
		})
	}
}
