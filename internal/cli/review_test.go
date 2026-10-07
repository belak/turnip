package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/tags"
)

// Tests for the findings of the steps 1-2 code review.

func (e *env) openDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(e.dir, "data", "turnip", "turnip.db"))
	assert.NoError(t, err)
	t.Cleanup(func() { d.Close() })
	return d
}

func TestStagingSymlinkRefused(t *testing.T) {
	for _, inside := range []bool{true, false} {
		name := "outside the master"
		if inside {
			name = "an album directory"
		}
		t.Run(name, func(t *testing.T) {
			e, tracks := imported(t, albumOpts{})
			target := t.TempDir()
			fixture.WriteFile(t, filepath.Join(target, "keep"), []byte("x"))
			if inside {
				target = filepath.Join(e.master, filepath.Dir(tracks[0]))
			}
			staging := filepath.Join(e.master, ".turnip", "staging")
			assert.NoError(t, os.RemoveAll(staging))
			assert.NoError(t, os.Symlink(target, staging))

			before := e.snapshot(t)
			code, _, stderr := e.cmd(t, "reconcile", "--apply")
			assert.Equal(t, exitFailure, code)
			assert.Contains(t, stderr, "symlink or not a directory")
			assert.Equal(t, before, e.snapshot(t))
			entries, err := os.ReadDir(target)
			assert.NoError(t, err)
			assert.NotEqual(t, 0, len(entries))
		})
	}
}

func TestDestinationCreatedAfterReview(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	e.writeConfig(t, renameConfig)
	intruder := filepath.Join(e.master, "Artist/Album [2000]/01 - Song 1.flac")
	r := &sideEffectReader{lines: []string{"y"}, before: map[int]func(){0: func() {
		fixture.WriteFile(t, intruder, []byte("someone else's"))
	}}}
	code, stdout, stderr := e.answerWith(t, r, "reconcile")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, "destination changed since the proposal")
	data, err := os.ReadFile(intruder)
	assert.NoError(t, err)
	assert.Equal(t, "someone else's", string(data))
	assert.True(t, e.exists(tracks[0]))
}

func TestDestinationCreatedDuringApply(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	e.writeConfig(t, "[analysis]\nreplaygain = false\n"+renameConfig)
	intruder := filepath.Join(e.master, "Artist/Album [2000]/02 - Song 2.flac")
	// Created while the first track is being retagged, after the
	// destinations were rechecked.
	setHook(t, crash.Staged, func() { fixture.WriteFile(t, intruder, []byte("someone else's")) })
	code, stdout, stderr := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	data, err := os.ReadFile(intruder)
	assert.NoError(t, err)
	assert.Equal(t, "someone else's", string(data))
	assert.True(t, e.exists(tracks[1]))
}

func TestEditDuringStaging(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	e.writeConfig(t, "[analysis]\nreplaygain = false\n")
	setHook(t, crash.Staged, func() { e.sameSizeEdit(t, tracks[0], "Song X") })
	code, _, stderr := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "changed since the proposal")
	assert.Equal(t, []string{"Song X"}, e.readTags(t, tracks[0])["TITLE"])

	crash.SetHook(nil)
	code, stdout, _ := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stdout, "conflict  01. Song 1.flac")
}

func TestEditDuringConflictReview(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	e.metaflac(t, tracks[0], "--remove-tag=TITLE", "--set-tag=TITLE=Edited")
	// Overwrite is chosen, but the file changes again before the answer.
	r := &sideEffectReader{lines: []string{"o", "y"}, before: map[int]func(){0: func() {
		e.metaflac(t, tracks[0], "--remove-tag=TITLE", "--set-tag=TITLE=Edited again")
	}}}
	code, stdout, stderr := e.answerWith(t, r, "reconcile")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "changed again while its conflict was reviewed")
	assert.Equal(t, []string{"Edited again"}, e.readTags(t, tracks[0])["TITLE"])
}

func TestDeclinedPinLeavesNoTrace(t *testing.T) {
	e, tracks := imported(t, albumOpts{})
	e.metaflac(t, tracks[0], "--remove-tag=TITLE", "--set-tag=TITLE=Edited")
	code, stdout, _ := e.answer(t, "p\nn\n", "reconcile")
	assert.Equal(t, exitOK, code, stdout)
	assert.Contains(t, stdout, "nothing applied")
	_, show, _ := e.cmd(t, "show", "true")
	assert.NotContains(t, show, "pinned")
	pins, err := e.openDB(t).Q.ListPins(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, 0, len(pins))
}

func TestReplacedAudioStaysBlocked(t *testing.T) {
	for _, zero := range []bool{false, true} {
		name := "with STREAMINFO MD5"
		if zero {
			name = "without STREAMINFO MD5"
		}
		t.Run(name, func(t *testing.T) {
			e, tracks := imported(t, albumOpts{})
			// Same tags, different audio.
			f, err := tags.Read(filepath.Join(e.master, tracks[0]))
			assert.NoError(t, err)
			path := filepath.Join(e.master, tracks[0])
			fixture.FLAC{Tone: 2500, ZeroMD5: zero}.Write(t, path)
			assert.NoError(t, tags.Write(path, f.Tags, f.Front, -1))

			for range 2 {
				code, stdout, _ := e.cmd(t, "reconcile", "--apply")
				assert.Equal(t, exitFailure, code, stdout)
				assert.Contains(t, stdout, "audio differs from the catalog")
			}
			_, status, _ := e.cmd(t, "status")
			assert.Contains(t, status, "replaced: 1 file(s)")
		})
	}
}

func TestHardKillRetagAndRename(t *testing.T) {
	for _, point := range []string{crash.ContentRenamed, crash.PathRenamed} {
		t.Run(point, func(t *testing.T) {
			e, _ := imported(t, albumOpts{sidecars: true})
			e.writeConfig(t, "[analysis]\nreplaygain = false\n"+renameConfig)
			e.crashAt(t, point, "", "reconcile", "--apply")
			e.recovers(t, nil)
			assert.False(t, e.exists("Artist/Album (2000)"))
		})
	}
}

func TestHardKillAfterAnalysisCommit(t *testing.T) {
	e, _ := imported(t, albumOpts{})
	d := e.openDB(t)
	_, err := d.Exec("UPDATE analysis SET settings_key = 'old'")
	assert.NoError(t, err)
	assert.NoError(t, d.Close())
	e.crashAt(t, crash.IntentCommitted, "", "reconcile", "--apply")
	_, stdout, _ := e.cmd(t, "reconcile", "--dry-run")
	assert.NotContains(t, stdout, "measure", "the committed analysis is kept")
	e.recovers(t, nil)
}

func TestHardKillAfterLastMoveRemovesOldDir(t *testing.T) {
	e, _ := imported(t, albumOpts{cover: 64, sidecars: true})
	e.writeConfig(t, renameConfig)
	// Two tracks, the cover, the .lrc, then rip.log last.
	e.crashAt(t, crash.PathRenamed+":5", "", "reconcile", "--apply")
	e.recovers(t, nil)
	assert.False(t, e.exists("Artist/Album (2000)"))
}

func TestMissingRequiredTags(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	fixture.FLAC{Tags: fixture.Tags("ALBUMARTIST", "A", "ALBUM", "X", "TITLE", "Song")}.Write(t, filepath.Join(e.master, "A/X/song.flac"))
	fixture.FLAC{Tags: fixture.Tags("ALBUMARTIST", "A", "ALBUM", "X", "TRACKNUMBER", "2"), Tone: 600}.Write(t, filepath.Join(e.master, "A/X/two.flac"))
	code, stdout, _ := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitFailure, code, stdout)
	assert.Contains(t, stdout, "A/X/song.flac: no track number (TRACKNUMBER)")
	assert.Contains(t, stdout, "A/X/two.flac: no title (TITLE)")
	assert.True(t, e.exists("A/X/song.flac"))
}

func TestUnsupportedDiscLayout(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	e.album(t, "Band/Set (1999)", albumOpts{artist: "Band", title: "Set", tracks: 2, discs: 2})
	fixture.WriteJPEG(t, filepath.Join(e.master, "Band/Set (1999)/Scans/back.jpg"), 10, 10)
	code, stdout, stderr := e.cmd(t, "import", "--dry-run", e.master)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "unsupported layout, not imported: Band/Set (1999)")
	assert.NotContains(t, stdout, "== Band/Set (1999)/CD1")
}

func TestFoldedFilenameCollision(t *testing.T) {
	// ß folds to ss, which case-insensitive filesystems still keep apart.
	e, _ := imported(t, albumOpts{tracks: 1, extra: []string{"TITLE", "Straße"}})
	fixture.WriteFile(t, filepath.Join(e.master, "Artist/Album (2000)/Strasse.flac"), []byte("not ours"))
	e.writeConfig(t, "[paths]\nalbum = ['albumartist', 'album + \" (\" + pad(year, 4) + \")\"', 'title']\n")
	code, stdout, _ := e.cmd(t, "reconcile", "--apply")
	assert.Equal(t, exitFailure, code, stdout)
	// A case-sensitive filesystem reaches the folded check; macOS's folds
	// ß itself and reports the exact path as taken.
	assert.True(t, strings.Contains(stdout, "collides with existing Artist/Album (2000)/Strasse.flac") ||
		strings.Contains(stdout, "destination exists and is not this album's: Artist/Album (2000)/Straße.flac"), stdout)
	data, err := os.ReadFile(filepath.Join(e.master, "Artist/Album (2000)/Strasse.flac"))
	assert.NoError(t, err)
	assert.Equal(t, "not ours", string(data))
}

func TestShowCheckNeedsMarker(t *testing.T) {
	e, _ := imported(t, albumOpts{})
	assert.NoError(t, os.RemoveAll(filepath.Join(e.master, ".turnip")))
	code, _, stderr := e.cmd(t, "show", "--check", "!matched")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "has no marker")
	code, _, _ = e.cmd(t, "show", "true")
	assert.Equal(t, exitOK, code)
}

func TestCueReferences(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	tracks := e.album(t, "Artist/Album (2000)", albumOpts{})
	cue := "REM x\nFILE \"01. Song 1.flac\" WAVE\n  TRACK 01 AUDIO\nFILE \"gone.wav\" WAVE\n"
	fixture.WriteFile(t, filepath.Join(e.master, "Artist/Album (2000)/album.cue"), []byte(cue))
	code, stdout, _ := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, stdout)
	assert.Contains(t, stdout, `cue album.cue: FILE "gone.wav" does not match any track`)
	assert.NotContains(t, stdout, `"01. Song 1.flac"`)

	e.writeConfig(t, renameConfig)
	_, stdout, _ = e.cmd(t, "reconcile", "--dry-run")
	assert.Contains(t, stdout, `cue album.cue: FILE "01. Song 1.flac" will no longer match its track after the renames`)
	data, err := os.ReadFile(filepath.Join(e.master, "Artist/Album (2000)/album.cue"))
	assert.NoError(t, err)
	assert.Equal(t, cue, string(data))
	assert.True(t, e.exists(tracks[0]))
}

func TestImportSnapshotKeepsEveryTag(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	tracks := e.album(t, "Artist/Album (2000)", albumOpts{beets: true, extra: []string{"COMMENT", "ripped", "ENCODER", "x"}})
	before := e.readTags(t, tracks[0])
	code, stdout, _ := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitOK, code, stdout)

	d := e.openDB(t)
	rows, err := d.Q.ListImportTags(context.Background())
	assert.NoError(t, err)
	snap, err := catalog.DecodeTags(rows[0].Tags)
	assert.NoError(t, err)
	assert.Equal(t, before, snap)
	for _, tag := range []string{"ALBUM ARTIST", "DISC", "TRACK", "YEAR", "COMMENT", "ENCODER", "REPLAYGAIN_TRACK_GAIN"} {
		_, ok := snap[tag]
		assert.True(t, ok, tag)
		if tag != "REPLAYGAIN_TRACK_GAIN" {
			_, ok = e.readTags(t, tracks[0])[tag]
			assert.False(t, ok, "%s still in the file", tag)
		}
	}
}

func TestSilentAlbumRefused(t *testing.T) {
	e := newEnv(t)
	e.initRoot(t)
	for i, name := range []string{"01. A.flac", "02. B.flac"} {
		fixture.FLAC{Silent: true, Tags: fixture.Tags("ALBUMARTIST", "A", "ALBUM", "Hush", "DATE", "2000",
			"TITLE", name[4:5], "TRACKNUMBER", string(rune('1'+i)))}.Write(t, filepath.Join(e.master, "A/Hush (2000)", name))
	}
	code, _, stderr := e.answer(t, "i\n", "import", e.master)
	assert.Equal(t, exitFailure, code)
	assert.Contains(t, stderr, "probably a bad rip")
	_, status, _ := e.cmd(t, "status")
	assert.Contains(t, status, "catalog: 0 album(s)")
}
