package tag_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/inspect"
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

// assertIdempotent applies a plan and plans again with the same request:
// the second plan must change nothing.
func assertIdempotent(t *testing.T, in tag.Input, p *tag.Plan) {
	t.Helper()
	a, disk := applied(in.Album, in.Disk, p)
	in.Album, in.Disk, in.Text = a, disk, disk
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
