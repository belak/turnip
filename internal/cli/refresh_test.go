package cli

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/mb"
)

func (e *env) cachedRelease(t *testing.T, id string) *mb.Release {
	t.Helper()
	r, _ := e.cachedReleaseRow(t, id)
	return r
}

// cachedReleaseRow returns a cached release and when it was fetched.
func (e *env) cachedReleaseRow(t *testing.T, id string) (*mb.Release, string) {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(e.dir, "data", "turnip", "turnip.db"))
	assert.NoError(t, err)
	defer d.Close()
	r, fetched, err := catalog.CachedRelease(ctx, d.Q, id)
	assert.NoError(t, err)
	return r, fetched
}

func (e *env) releaseHits(mbs *mbServer) int {
	n := 0
	for _, h := range mbs.requests() {
		if strings.HasPrefix(h, "release ") {
			n++
		}
	}
	return n
}

func TestFixRefresh(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	e.importOne(t, mbs)
	editor(t, replace(`title  = "Track 1"`, `title  = "Mine"`))
	code, _, stderr := e.answer(t, "a\n", "edit", filepath.Join(e.master, imported))
	assert.Equal(t, exitOK, code, stderr)

	mbs.update(mbid(1), func(r *mb.Release) {
		r.Media[0].Tracks[0].Title = "Upstream 1"
		r.Media[0].Tracks[1].Title = "Upstream 2"
	})

	// Fetched moments ago, so a plain --refresh skips it.
	hits := e.releaseHits(mbs)
	code, stdout, _ := e.cmd(t, "fix", "-n", "--refresh")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "1 album unchanged")
	assert.Equal(t, hits, e.releaseHits(mbs))

	// Declining keeps the old data.
	code, stdout, stderr = e.answer(t, "q\n", "fix", "--refresh=all")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "TITLE  Track 2  →  Upstream 2  MB")
	assert.NotContains(t, stdout, "Mine  →")
	assert.Equal(t, "Track 2", e.cachedRelease(t, mbid(1)).Media[0].Tracks[1].Title)

	code, stdout, stderr = e.answer(t, "a\n", "fix", "--refresh=all", filepath.Join(e.master, imported))
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Equal(t, "Upstream 2", e.cachedRelease(t, mbid(1)).Media[0].Tracks[1].Title)
	assert.Equal(t, []string{"Upstream 2"}, e.readTags(t, "Artist/Album (2000)/02. Upstream 2.flac")["TITLE"])
	al := e.albums(t)[0]
	assert.Equal(t, []string{"Mine"}, al.Tracks[0].Fields["title"].Values, "the override stays")
	assert.True(t, al.Tracks[0].Fields["title"].Override)
}

// A refresh that changes no value is still shown and recorded only on
// approval.
func TestFixRefreshNoChanges(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	e.importOne(t, mbs)
	_, before := e.cachedReleaseRow(t, mbid(1))

	code, stdout, stderr := e.cmd(t, "fix", "-n", "--refresh=all")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, refreshNote)
	assert.Contains(t, stdout, "0 albums unchanged")
	_, fetched := e.cachedReleaseRow(t, mbid(1))
	assert.Equal(t, before, fetched)

	code, stdout, stderr = e.answer(t, "q\n", "fix", "--refresh=all")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, refreshNote)
	assert.Contains(t, stdout, "0 albums fixed, 0 albums unchanged")
	_, fetched = e.cachedReleaseRow(t, mbid(1))
	assert.Equal(t, before, fetched)

	code, stdout, stderr = e.answer(t, "a\n", "fix", "--refresh=all")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "1 album fixed, 0 albums unchanged")
	_, fetched = e.cachedReleaseRow(t, mbid(1))
	assert.NotEqual(t, before, fetched)

	// Fetched moments ago, so a plain --refresh skips it.
	hits := e.releaseHits(mbs)
	code, stdout, _ = e.cmd(t, "fix", "-n", "--refresh")
	assert.Equal(t, exitOK, code)
	assert.Contains(t, stdout, "1 album unchanged")
	assert.Equal(t, hits, e.releaseHits(mbs))
}

const refreshNote = "release: refreshed with no changed values; its fetch time is recorded"

func TestFixRefreshAfter(t *testing.T) {
	e := newEnv(t)
	mbs := newMBServer(t)
	e.importOne(t, mbs)
	e.writeConfig(t, "[musicbrainz]\nrefresh_after = \"0s\"\n")
	hits := e.releaseHits(mbs)
	code, stdout, stderr := e.answer(t, "", "fix", "--refresh")
	assert.Equal(t, exitOK, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Equal(t, hits+1, e.releaseHits(mbs))

	code, _, stderr = e.cmd(t, "fix", "-n", "--refresh=some")
	assert.Equal(t, exitUsage, code)
	assert.Contains(t, stderr, "--refresh=all")
}
