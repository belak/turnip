package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/crash"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/fixture"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/fsafe"
)

const renameDir = "Artist/Album (2000)"

// named is a track file to write: its name now, the title and number it
// is tagged with, and the name those give it.
type named struct {
	file   string
	title  string
	number int
	want   string
}

// namedAlbum writes and records an album under renameDir, each file with
// its own audio, and returns each file's audio identity by wanted name.
func (e *env) namedAlbum(t *testing.T, files []named) map[string]string {
	t.Helper()
	ids := map[string]string{}
	var names []string
	for i, f := range files {
		abs := filepath.Join(e.master, renameDir, f.file)
		fixture.FLAC{Tags: fixture.Tags("ALBUMARTIST", "Artist", "ALBUM", "Album", "DATE", "2000",
			"TITLE", f.title, "ARTIST", "Artist", "TRACKNUMBER", fmt.Sprint(f.number)), Tone: 300 + 37*i}.Write(t, abs)
		id, err := flac.AudioIdentity(context.Background(), abs)
		assert.NoError(t, err)
		ids[f.want] = id
		names = append(names, f.file)
	}
	e.record(t, renameDir, names)
	return ids
}

// checkRenamed checks that the album directory holds exactly the wanted
// files, each with the audio that wanted it, and that the library
// records them there.
func (e *env) checkRenamed(t *testing.T, ids map[string]string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(e.master, renameDir))
	assert.NoError(t, err)
	var got, want []string
	for _, en := range entries {
		got = append(got, en.Name())
	}
	for name := range ids {
		want = append(want, name)
	}
	slices.Sort(want)
	assert.Equal(t, want, got, "no file lost, left at a temporary name, or duplicated")
	for name, id := range ids {
		have, err := flac.AudioIdentity(context.Background(), filepath.Join(e.master, renameDir, name))
		assert.NoError(t, err)
		assert.Equal(t, id, have, "%s holds the audio that wanted it", name)
	}
	recorded := map[string]string{}
	for _, tr := range e.albums(t)[0].Tracks {
		recorded[tr.File] = tr.AudioID
	}
	assert.Equal(t, ids, recorded)
}

// cycle3 is a three-way cycle: each file wants the next one's name.
var cycle3 = []named{
	{"01. Song 1.flac", "Song 2", 2, "02. Song 2.flac"},
	{"02. Song 2.flac", "Song 3", 3, "03. Song 3.flac"},
	{"03. Song 3.flac", "Song 1", 1, "01. Song 1.flac"},
}

func TestFixRenames(t *testing.T) {
	tests := map[string][]named{
		"swap": {
			{"01. Song 1.flac", "Song 2", 2, "02. Song 2.flac"},
			{"02. Song 2.flac", "Song 1", 1, "01. Song 1.flac"},
		},
		"cycle": cycle3,
		"chain": {
			{"01. Song 1.flac", "Song 2", 2, "02. Song 2.flac"},
			{"02. Song 2.flac", "Song 3", 3, "03. Song 3.flac"},
		},
		"case only": {
			{"01. song 1.flac", "Song 1", 1, "01. Song 1.flac"},
		},
	}
	for name, files := range tests {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			ids := e.namedAlbum(t, files)
			code, stdout, stderr := e.answer(t, "a\n", "fix")
			assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Contains(t, stdout, "1 album fixed")
			e.checkRenamed(t, ids)
			for _, f := range files {
				title := e.readTags(t, renameDir+"/"+f.want)["TITLE"]
				assert.Equal(t, []string{f.title}, title)
			}
		})
	}
}

func TestFixRenameCrashResumes(t *testing.T) {
	for _, point := range []string{
		crash.TempRenamed,        // one file at its temporary name, unrecorded
		crash.TempRenamed + "@3", // all at temporary names, the last unrecorded
		crash.PathRenamed,        // one at its final name, unrecorded
		crash.PathRenamed + "@2", // one recorded at its final name, one not
	} {
		t.Run(point, func(t *testing.T) {
			e := newEnv(t)
			ids := e.namedAlbum(t, cycle3)
			e.crashAt(t, point, "a\n", "fix")

			code, stdout, stderr := e.answer(t, "a\n", "fix")
			assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
			e.checkRenamed(t, ids)
			code, stdout, _ = e.answer(t, "", "fix")
			assert.Equal(t, exitOK, code)
			assert.Contains(t, stdout, "0 albums fixed, 1 album unchanged")
		})
	}
}

// A file at a track's temporary name that does not hold the track's
// audio is reported and left alone.
func TestFixRefusesUnverifiedTemp(t *testing.T) {
	e := newEnv(t)
	e.namedAlbum(t, []named{
		{"01. Song 1.flac", "Song 2", 2, "02. Song 2.flac"},
		{"02. Song 2.flac", "Song 1", 1, "01. Song 1.flac"},
	})
	tr := e.albums(t)[0].Tracks[0]
	assert.NoError(t, os.Remove(filepath.Join(e.master, renameDir, tr.File)))
	temp := filepath.Join(e.master, renameDir, fsafe.TempName(tr.ID, ".flac"))
	fixture.FLAC{Tone: 1000}.Write(t, temp)
	before := e.snapshot(t)

	code, stdout, stderr := e.answer(t, "a\n", "fix")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, filepath.Base(temp)+" does not hold this track's audio")
	assert.Equal(t, before, e.snapshot(t))
	assert.Equal(t, "01. Song 1.flac", e.albums(t)[0].Tracks[0].File)
}

// setValue sets one field of a track in the library, as an edit would.
func (e *env) setValue(t *testing.T, trackID int64, field, value string) {
	t.Helper()
	d, err := db.Open(context.Background(), e.dbFile())
	assert.NoError(t, err)
	defer d.Close()
	_, err = d.Exec(`UPDATE fields SET value = ? WHERE track_id = ? AND field = ?`,
		`["`+value+`"]`, trackID, field)
	assert.NoError(t, err)
}

func TestMirrorMoveSwap(t *testing.T) {
	for _, point := range []string{"", crash.OutputTempMoved, crash.OutputMoved} {
		t.Run("crash at "+point, func(t *testing.T) {
			e := newEnv(t)
			root := e.withMirror(t, "car", "format = \"flac\"\n")
			e.local(t, renameDir, 2)
			code, stdout, stderr := e.answer(t, "a\n", "mirror", "car")
			assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
			one := filepath.Join(root, renameDir, "01. Song 1.flac")
			two := filepath.Join(root, renameDir, "02. Song 2.flac")
			md5One, err := flac.StreamMD5(one)
			assert.NoError(t, err)
			md5Two, err := flac.StreamMD5(two)
			assert.NoError(t, err)

			// Swap the two tracks' titles and numbers in the library.
			tracks := e.albums(t)[0].Tracks
			e.setValue(t, tracks[0].ID, "title", "Song 2")
			e.setValue(t, tracks[0].ID, "number", "2")
			e.setValue(t, tracks[1].ID, "title", "Song 1")
			e.setValue(t, tracks[1].ID, "number", "1")

			if point != "" {
				e.crashAt(t, point, "a\n", "mirror", "car")
			}
			code, stdout, stderr = e.answer(t, "a\n", "mirror", "car")
			assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.NotContains(t, stdout, "encode", "the files move rather than re-encode")
			got, err := flac.StreamMD5(one)
			assert.NoError(t, err)
			assert.Equal(t, md5Two, got)
			got, err = flac.StreamMD5(two)
			assert.NoError(t, err)
			assert.Equal(t, md5One, got)
			assert.Equal(t, []string{"Song 1"}, readMirror(t, root, renameDir+"/01. Song 1.flac").Tags["TITLE"])
			entries, err := os.ReadDir(filepath.Join(root, renameDir))
			assert.NoError(t, err)
			assert.Equal(t, 2, len(entries), "no temporary or extra files: %v", entries)

			code, stdout, _ = e.cmd(t, "mirror")
			assert.Equal(t, exitOK, code)
			assert.Contains(t, stdout, "up to date")
		})
	}
}

// A leftover file at a renaming track's temporary name stops the album
// before anything moves.
func TestFixRefusesTempInTheWay(t *testing.T) {
	e := newEnv(t)
	e.namedAlbum(t, []named{
		{"01. Song 1.flac", "Song 2", 2, "02. Song 2.flac"},
		{"02. Song 2.flac", "Song 1", 1, "01. Song 1.flac"},
	})
	tr := e.albums(t)[0].Tracks[0]
	temp := fsafe.TempName(tr.ID, ".flac")
	fixture.WriteFile(t, filepath.Join(e.master, renameDir, temp), []byte("x"))
	before := e.snapshot(t)

	code, stdout, stderr := e.answer(t, "a\n", "fix")
	assert.Equal(t, exitFailure, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stderr, temp+" is in the way of the rename")
	assert.Equal(t, before, e.snapshot(t))
}

// A new mirror file can take the path a moving file leaves.
func TestMirrorNewFileTakesMovedPath(t *testing.T) {
	e := newEnv(t)
	root := e.withMirror(t, "car", "format = \"flac\"\n")
	e.local(t, renameDir, 2)
	code, stdout, stderr := e.answer(t, "a\n", "mirror", "car")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)

	// Track 1 loses its mirror file and swaps places with track 2, so it
	// is written new at the path track 2's file moves away from.
	tracks := e.albums(t)[0].Tracks
	assert.NoError(t, os.Remove(filepath.Join(root, renameDir, "01. Song 1.flac")))
	d, err := db.Open(context.Background(), e.dbFile())
	assert.NoError(t, err)
	_, err = d.Exec(`DELETE FROM mirror_files WHERE track_id = ?`, tracks[0].ID)
	assert.NoError(t, err)
	assert.NoError(t, d.Close())
	e.setValue(t, tracks[0].ID, "title", "Song 2")
	e.setValue(t, tracks[0].ID, "number", "2")
	e.setValue(t, tracks[1].ID, "title", "Song 1")
	e.setValue(t, tracks[1].ID, "number", "1")

	code, stdout, stderr = e.answer(t, "a\n", "mirror", "car")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	for _, name := range []string{"01. Song 1.flac", "02. Song 2.flac"} {
		title := []string{name[4:10]}
		assert.Equal(t, title, readMirror(t, root, renameDir+"/"+name).Tags["TITLE"])
	}
	entries, err := os.ReadDir(filepath.Join(root, renameDir))
	assert.NoError(t, err)
	assert.Equal(t, 2, len(entries), "no temporary or extra files: %v", entries)
}
