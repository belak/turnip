package tag_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/intent"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tag"
	"github.com/belak/turnip/internal/testkit"
)

const dir = "/music/Miles Davis/Kind of Blue"

// release is release n of title by artist, with the titled tracks.
func release(n int, title, artist string, titles ...string) *mb.Release {
	return testkit.Release(n, testkit.ReleaseOpts{
		Title: title, Artist: artist, Date: "1997", FirstDate: "1959-08-17", Label: "CK " + strconv.Itoa(n), Titles: titles,
	})
}

func album(files ...inspect.File) *inspect.Album { return testkit.Album(dir, files...) }

// applied returns the album and turnip.toml as they are after a plan is
// applied, as the executor writes them.
func applied(a *inspect.Album, disk []byte, p *tag.Plan) (*inspect.Album, []byte) {
	if p.Intent != nil {
		disk = p.Intent
	}
	return testkit.ApplyEdits(a, p.Edits), disk
}

// parse parses turnip.toml text for a's files, nil for no text.
func parse(t *testing.T, a *inspect.Album, text []byte, fields []string) *intent.Intent {
	t.Helper()
	if text == nil {
		return nil
	}
	in, err := intent.Parse(text, intent.Files(a), fields)
	assert.NoError(t, err)
	return in
}

// assertIdempotent applies a plan and plans again with the same request:
// the second plan must change nothing.
func assertIdempotent(t *testing.T, in tag.Input, p *tag.Plan) {
	t.Helper()
	var disk []byte
	if in.Disk != nil {
		disk = in.Disk.Text
	}
	a, disk := applied(in.Album, disk, p)
	in.Album, in.Disk = a, parse(t, a, disk, in.Fields)
	in.Cur = in.Disk
	in.Fetched, in.Refresh, in.Keep = false, false, nil
	again, err := tag.Make(in)
	assert.NoError(t, err)
	assert.False(t, again.Changes(), "second plan changes things:\n%s", screen(again))
}

func screen(p *tag.Plan) string {
	var b strings.Builder
	review.Render(&b, &p.Screen, review.Options{})
	return b.String()
}

// screenAll is the screen with every tag shown, as v shows it.
func screenAll(p *tag.Plan) string {
	var b strings.Builder
	review.Render(&b, &p.Screen, review.Options{All: true})
	return b.String()
}
