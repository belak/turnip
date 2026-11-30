package intent

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/inspect"
)

// Read reads an album's turnip.toml, or nil when it has none.
func Read(dir string) ([]byte, error) {
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", FileName, err)
	}
	if data == nil {
		data = []byte{}
	}
	return data, nil
}

// Write replaces an album's turnip.toml: a temporary file in the album
// directory, synced, then renamed into place.
func Write(dir string, data []byte) error {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	tmp := filepath.Join(dir, inspect.TempPrefix+FileName+"-"+hex.EncodeToString(b[:]))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("write %s: %w", FileName, err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(dir, FileName))
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", FileName, err)
	}
	crash.Point(crash.IntentWritten)
	return nil
}

// Keep is how many backups of each album's turnip.toml Backups keeps.
const Keep = 5

// Backups holds old copies of turnip.toml, outside the album directory.
type Backups struct {
	// Dir holds one directory per album, named by a hash of its absolute
	// path.
	Dir string
}

// DefaultBackups returns the backups at $XDG_STATE_HOME/turnip/backups.
func DefaultBackups() (Backups, error) {
	dir, err := config.XDGDir("XDG_STATE_HOME", filepath.Join(".local", "state"))
	if err != nil {
		return Backups{}, err
	}
	return Backups{Dir: filepath.Join(dir, "turnip", "backups")}, nil
}

// Save stores a copy of an album's turnip.toml taken at now and removes
// all but the newest Keep. It returns the copy's path.
func (b Backups) Save(albumDir string, data []byte, now time.Time) (string, error) {
	sum := sha256.Sum256([]byte(albumDir))
	dir := filepath.Join(b.Dir, hex.EncodeToString(sum[:16]))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("back up %s: %w", FileName, err)
	}
	path := filepath.Join(dir, FileName+"."+now.UTC().Format("20060102T150405.000000000Z"))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", fmt.Errorf("back up %s: %w", FileName, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), FileName+".") {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	for len(names) > Keep {
		if err := os.Remove(filepath.Join(dir, names[0])); err != nil {
			return "", err
		}
		names = names[1:]
	}
	return path, nil
}
