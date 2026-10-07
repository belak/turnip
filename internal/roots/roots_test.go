package roots

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
)

func catalog(t *testing.T) *dbq.Queries {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "turnip.db"))
	assert.NoError(t, err)
	t.Cleanup(func() { d.Close() })
	return d.Q
}

func TestInit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	master := filepath.Join(dir, "media", "Music Lossless")
	mp3 := filepath.Join(dir, "mp3")
	assert.NoError(t, os.MkdirAll(master, 0o755))
	assert.NoError(t, os.MkdirAll(mp3, 0o755))

	q := catalog(t)

	// Check fails before init and names the command to run.
	err := Check(ctx, q, "master", master)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "doctor --init-root")

	// A directory inside a mount and an empty profile root both work.
	out, m, err := Init(ctx, q, "master", master)
	assert.NoError(t, err)
	assert.Equal(t, Created, out)
	assert.Equal(t, "master", m.Kind)
	assert.NoError(t, Check(ctx, q, "master", master))

	out, _, err = Init(ctx, q, "profile:mp3", mp3)
	assert.NoError(t, err)
	assert.Equal(t, Created, out)

	out, again, err := Init(ctx, q, "master", master)
	assert.NoError(t, err)
	assert.Equal(t, Already, out)
	assert.Equal(t, m, again)

	// A second master root is refused, with or without a marker.
	other := filepath.Join(dir, "other")
	assert.NoError(t, os.Mkdir(other, 0o755))
	_, _, err = Init(ctx, q, "master", other)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "catalog already has a master root")
	assert.Error(t, Check(ctx, q, "master", other))

	fresh := catalog(t)
	_, _, err = Init(ctx, fresh, "master", other)
	assert.NoError(t, err)
	_, _, err = Init(ctx, q, "master", other)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "but the catalog's master root is")

	// Kind mismatch.
	_, _, err = Init(ctx, catalog(t), "profile:mp3", master)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "marked as a master root")

	// Recovery: a fresh catalog enrolls the existing marker.
	recovered := catalog(t)
	out, enrolled, err := Init(ctx, recovered, "master", master)
	assert.NoError(t, err)
	assert.Equal(t, Enrolled, out)
	assert.Equal(t, m.ID, enrolled.ID)
	assert.NoError(t, Check(ctx, recovered, "master", master))

	// A missing marker (unmounted share) fails the gate.
	assert.NoError(t, os.RemoveAll(filepath.Join(master, StateDir)))
	err = Check(ctx, q, "master", master)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "has no marker")

	// A not-a-directory and a missing path are errors.
	_, _, err = Init(ctx, catalog(t), "master", filepath.Join(dir, "nope"))
	assert.Error(t, err)
}

func TestCheckUpdatesMovedRoot(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	old := filepath.Join(dir, "old")
	assert.NoError(t, os.Mkdir(old, 0o755))
	q := catalog(t)
	_, _, err := Init(ctx, q, "master", old)
	assert.NoError(t, err)

	moved := filepath.Join(dir, "moved")
	assert.NoError(t, os.Rename(old, moved))
	assert.NoError(t, Check(ctx, q, "master", moved))
	roots, err := q.ListRoots(ctx)
	assert.NoError(t, err)
	assert.Equal(t, moved, roots[0].Path)
}

func TestReadMarkerRejectsJunk(t *testing.T) {
	root := t.TempDir()
	assert.NoError(t, os.MkdirAll(filepath.Join(root, StateDir), 0o755))
	assert.NoError(t, os.WriteFile(MarkerPath(root), []byte("id = \"x\"\n"), 0o644))
	_, err := ReadMarker(root)
	assert.Error(t, err)
	assert.NoError(t, os.WriteFile(MarkerPath(root), []byte("id = \"x\"\nkind = \"master\"\nextra = 1\n"), 0o644))
	_, err = ReadMarker(root)
	assert.Error(t, err)
}

func TestMarkerRefusesLinkedStateDir(t *testing.T) {
	ctx := context.Background()
	elsewhere := t.TempDir()
	q := catalog(t)
	_, _, err := Init(ctx, q, "master", elsewhere)
	assert.NoError(t, err)

	root := t.TempDir()
	assert.NoError(t, os.Symlink(filepath.Join(elsewhere, StateDir), filepath.Join(root, StateDir)))
	_, err = ReadMarker(root)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "symlink")
	_, _, err = Init(ctx, catalog(t), "master", root)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "symlink")
}
