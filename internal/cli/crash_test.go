package cli

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/fixture"
)

// recovers checks that a rerun after a hard kill records completed work,
// finishes the rest without conflicts, and leaves no staging behind.
func (e *env) recovers(t *testing.T, want []string) {
	t.Helper()
	code, stdout, stderr := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.NotContains(t, stdout, "conflict")
	assert.Equal(t, 0, len(e.staging(t)))

	code, stdout, _ = e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "no changes")
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "config gate: clear")
	assert.NotContains(t, status, "out of date")
	assert.NotContains(t, status, "conflicts")
	if want != nil {
		assert.Equal(t, want, keys(e.snapshot(t)))
	}
}

func TestHardKillReconcile(t *testing.T) {
	tests := []struct {
		name   string
		config string
		point  string
		want   []string
	}{
		{
			name:   "retag, between rename and record",
			config: "[analysis]\nreplaygain = false\n",
			point:  crash.ContentRenamed,
			want: []string{
				"Artist/Album (2000)/01. Song 1.flac", "Artist/Album (2000)/01. Song 1.lrc",
				"Artist/Album (2000)/02. Song 2.flac", "Artist/Album (2000)/cover.jpg", "Artist/Album (2000)/rip.log",
			},
		},
		{
			name:   "second retag",
			config: "[analysis]\nreplaygain = false\n",
			point:  crash.ContentRenamed + ":2",
		},
		{
			name:   "rename only, between rename and record",
			config: renameConfig,
			point:  crash.PathRenamed,
			want: []string{
				"Artist/Album [2000]/01 - Song 1.flac", "Artist/Album [2000]/01 - Song 1.lrc",
				"Artist/Album [2000]/02 - Song 2.flac", "Artist/Album [2000]/cover.jpg", "Artist/Album [2000]/rip.log",
			},
		},
		{
			name:   "cover rewrite, between rename and record",
			config: "[art]\nmaster_max = 50\n",
			point:  crash.ContentRenamed,
		},
		{
			name:   "cover move",
			config: renameConfig,
			point:  crash.PathRenamed + ":3",
		},
		{
			name:   "paired sidecar move",
			config: renameConfig,
			point:  crash.PathRenamed + ":4",
		},
		{
			name:   "sidecar move",
			config: renameConfig,
			point:  crash.PathRenamed + ":5",
			want: []string{
				"Artist/Album [2000]/01 - Song 1.flac", "Artist/Album [2000]/01 - Song 1.lrc",
				"Artist/Album [2000]/02 - Song 2.flac", "Artist/Album [2000]/cover.jpg", "Artist/Album [2000]/rip.log",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _ := imported(t, albumOpts{cover: 64, sidecars: true})
			e.writeConfig(t, tt.config)
			e.crashAt(t, tt.point, "", "reconcile", "--apply")
			e.recovers(t, tt.want)
		})
	}
}

func TestHardKillImport(t *testing.T) {
	tests := []struct {
		name  string
		point string
		cover int
	}{
		{name: "after the catalog commit", point: crash.ImportCommitted},
		{name: "during the first write", point: crash.ContentRenamed},
		{name: "after extracting the cover, before the commit", point: crash.CoverCreated, cover: 64},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			e.initRoot(t)
			e.album(t, "Artist/Album (2000)", albumOpts{beets: true, cover: tt.cover})
			e.crashAt(t, tt.point, "i\n", "import", e.master)

			// Uncatalogued leftovers are taken in by importing again.
			code, stdout, stderr := e.answer(t, "i\n", "import", e.master)
			assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
			e.recovers(t, nil)
			_, show, _ := e.cmd(t, "show", "true")
			assert.NotContains(t, show, "*")
		})
	}
}

func TestInterruptImport(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	e.album(t, "Artist/Album (2000)", albumOpts{beets: true, tracks: 3})
	fixture.WriteJPEG(t, filepath.Join(e.master, "Artist/Album (2000)/cover.jpg"), 100, 100)

	ctx, cancel := context.WithCancel(context.Background())
	setCancelHook(t, crash.ContentRenamed, cancel)
	code, stdout, stderr := answerCtx(t, ctx, e, "i\n", "import", e.master)
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "interrupted; run turnip reconcile to finish it")
	assert.Contains(t, stderr, "interrupted; remaining albums were not imported")
	assert.Contains(t, stdout, "1 album(s) proposed: 0 imported")
	assert.Contains(t, stdout, "file operations")

	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "catalog: 1 album(s)")
	assert.Contains(t, status, "out of date")
	e.recovers(t, nil)
}
