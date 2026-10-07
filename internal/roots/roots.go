// Package roots manages root markers: <root>/.turnip/root.toml, which ties
// a directory to a root ID recorded in the catalog.
package roots

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/pelletier/go-toml/v2"

	"github.com/belak/turnip/internal/db/dbq"
)

// StateDir is the directory Turnip owns inside every root. Walks skip it.
const StateDir = ".turnip"

// markerName is the marker file inside StateDir.
const markerName = "root.toml"

// Marker is the content of a root marker.
type Marker struct {
	ID   string `toml:"id"`
	Kind string `toml:"kind"`
}

// MarkerPath returns the marker path for a root.
func MarkerPath(root string) string {
	return filepath.Join(root, StateDir, markerName)
}

// ReadMarker reads a root's marker. A missing marker returns an error
// matching fs.ErrNotExist.
func ReadMarker(root string) (Marker, error) {
	if err := checkStateDir(root); err != nil {
		return Marker{}, err
	}
	data, err := os.ReadFile(MarkerPath(root))
	if err != nil {
		return Marker{}, err
	}
	var m Marker
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Marker{}, fmt.Errorf("%s: %w", MarkerPath(root), err)
	}
	if m.ID == "" || m.Kind == "" {
		return Marker{}, fmt.Errorf("%s: id and kind are required", MarkerPath(root))
	}
	return m, nil
}

// checkStateDir refuses a state directory that is a symlink or not a
// directory, so a marker is never read from or written to another tree.
// A missing directory returns an error matching fs.ErrNotExist.
func checkStateDir(root string) error {
	dir := filepath.Join(root, StateDir)
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%s is a symlink or not a directory", dir)
	}
	return nil
}

func writeMarker(root string, m Marker) error {
	data, err := toml.Marshal(m)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, StateDir)
	if err := checkStateDir(root); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Mkdir(dir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	if err := checkStateDir(root); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, markerName+".*")
	if err != nil {
		return fmt.Errorf("write marker: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	header := []byte("# Turnip root marker. Do not edit or copy to another tree.\n")
	if _, err := tmp.Write(append(header, data...)); err != nil {
		tmp.Close()
		return fmt.Errorf("write marker: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("write marker: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write marker: %w", err)
	}
	if err := os.Rename(tmp.Name(), MarkerPath(root)); err != nil {
		return fmt.Errorf("write marker: %w", err)
	}
	return nil
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// Outcome is what Init did.
type Outcome uint8

// Init outcomes.
const (
	// Created wrote a new marker and recorded it.
	Created Outcome = iota + 1
	// Enrolled recorded an existing marker in a catalog that had no root of
	// its kind.
	Enrolled
	// Already found the marker already recorded.
	Already
)

func (o Outcome) String() string {
	switch o {
	case Created:
		return "created"
	case Enrolled:
		return "enrolled"
	case Already:
		return "already initialized"
	default:
		return "unknown"
	}
}

// Init creates or enrolls the marker of a root of the given kind at path,
// which must be an existing directory.
func Init(ctx context.Context, q *dbq.Queries, kind, path string) (Outcome, Marker, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, Marker{}, err
	}
	if !info.IsDir() {
		return 0, Marker{}, fmt.Errorf("%s is not a directory", path)
	}

	known, err := byKind(ctx, q, kind)
	if err != nil {
		return 0, Marker{}, err
	}

	m, err := ReadMarker(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if known != nil {
			return 0, Marker{}, fmt.Errorf("catalog already has a %s root %s, last at %s, and %s has no marker; restore that root's marker rather than starting a new one",
				kind, known.ID, known.Path, path)
		}
		id, err := newID()
		if err != nil {
			return 0, Marker{}, fmt.Errorf("generate root id: %w", err)
		}
		m = Marker{ID: id, Kind: kind}
		if err := writeMarker(path, m); err != nil {
			return 0, Marker{}, err
		}
		if err := q.InsertRoot(ctx, dbq.InsertRootParams{ID: m.ID, Kind: kind, Path: path}); err != nil {
			return 0, Marker{}, fmt.Errorf("record root: %w", err)
		}
		return Created, m, nil
	case err != nil:
		return 0, Marker{}, err
	}

	if m.Kind != kind {
		return 0, Marker{}, fmt.Errorf("%s is marked as a %s root, not %s", path, m.Kind, kind)
	}
	switch {
	case known == nil:
		if err := q.InsertRoot(ctx, dbq.InsertRootParams{ID: m.ID, Kind: kind, Path: path}); err != nil {
			return 0, Marker{}, fmt.Errorf("record root: %w", err)
		}
		return Enrolled, m, nil
	case known.ID == m.ID:
		if known.Path != path {
			if err := q.UpdateRootPath(ctx, dbq.UpdateRootPathParams{Path: path, ID: m.ID}); err != nil {
				return 0, Marker{}, fmt.Errorf("record root path: %w", err)
			}
		}
		return Already, m, nil
	default:
		return 0, Marker{}, fmt.Errorf("%s has root id %s, but the catalog's %s root is %s, last at %s",
			path, m.ID, kind, known.ID, known.Path)
	}
}

// Check is the root gate: the marker at path must exist and match the
// catalog's root of that kind. A moved root has its recorded path updated.
func Check(ctx context.Context, q *dbq.Queries, kind, path string) error {
	known, err := byKind(ctx, q, kind)
	if err != nil {
		return err
	}
	m, err := ReadMarker(path)
	if errors.Is(err, fs.ErrNotExist) {
		if known == nil {
			return fmt.Errorf("%s root %s is not initialized; run: turnip doctor --init-root %q", kind, path, path)
		}
		return fmt.Errorf("%s root %s has no marker (unmounted, or not the tree the catalog knows, last at %s)", kind, path, known.Path)
	}
	if err != nil {
		return err
	}
	if known == nil {
		return fmt.Errorf("%s root %s has marker %s, which the catalog does not know; run: turnip doctor --init-root %q", kind, path, m.ID, path)
	}
	if m.Kind != kind || m.ID != known.ID {
		return fmt.Errorf("%s root %s has marker %s (%s), but the catalog expects %s", kind, path, m.ID, m.Kind, known.ID)
	}
	if known.Path != path {
		if err := q.UpdateRootPath(ctx, dbq.UpdateRootPathParams{Path: path, ID: m.ID}); err != nil {
			return fmt.Errorf("record root path: %w", err)
		}
	}
	return nil
}

func byKind(ctx context.Context, q *dbq.Queries, kind string) (*dbq.Root, error) {
	all, err := q.ListRoots(ctx)
	if err != nil {
		return nil, fmt.Errorf("list roots: %w", err)
	}
	for _, r := range all {
		if r.Kind == kind {
			return &r, nil
		}
	}
	return nil, nil
}
