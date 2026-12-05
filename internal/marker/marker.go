// Package marker reads and writes the hidden files that mark a directory
// as turnip's library root or a mirror's. An unmounted share leaves an
// empty directory behind, which looks like a new library or mirror; the
// marker tells the two apart, so turnip refuses to write into it.
package marker

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/belak/turnip/internal/fsafe"
)

// The marker files. A mirror's holds its name; the library's holds
// LibraryContent.
const (
	Library        = ".turnip-library"
	Mirror         = ".turnip-mirror"
	LibraryContent = "library"
)

// ErrMissing reports a directory without its marker.
var ErrMissing = errors.New("marker missing")

// Read returns the content of the marker file in dir: for a mirror, its
// name. A missing marker is ErrMissing.
func Read(dir, file string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, file))
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("no %s in %s: %w", file, dir, ErrMissing)
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// Check returns an error unless dir holds the marker file with the
// content want.
func Check(dir, file, want string) error {
	got, err := Read(dir, file)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s is marked %q, not %q (see %s)", dir, got, want, file)
	}
	return nil
}

// Write marks dir with the marker file holding content. It reports false
// when the marker is already there with that content, and fails when it
// is there with other content.
func Write(dir, file, content string) (bool, error) {
	err := Check(dir, file, content)
	switch {
	case err == nil:
		return false, nil
	case !errors.Is(err, ErrMissing):
		return false, err
	}
	if err := fsafe.WriteFile(filepath.Join(dir, file), []byte(content+"\n")); err != nil {
		return false, err
	}
	return true, nil
}
