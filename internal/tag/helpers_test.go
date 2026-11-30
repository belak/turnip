package tag_test

import (
	"crypto/md5"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/mb"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/tag"
	"github.com/belak/turnip/internal/tags"
)

var update = flag.Bool("update", false, "rewrite golden files")

const dir = "/music/Miles Davis/Kind of Blue"

func mbid(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

func audioID(name string) string {
	sum := md5.Sum([]byte(name))
	return hex.EncodeToString(sum[:])
}

func credit(name string) []mb.Credit {
	return []mb.Credit{{Name: name, Artist: mb.Artist{ID: "artist-" + name, Name: name, SortName: name}}}
}

// release builds release n with one medium of titled tracks, each 400 ms.
func release(n int, title, artist string, titles ...string) *mb.Release {
	r := &mb.Release{
		ID: mbid(n), Title: title, Date: "1997", Country: "US", Status: "Official",
		ArtistCredit: credit(artist),
		ReleaseGroup: mb.ReleaseGroup{ID: fmt.Sprintf("10000000-0000-4000-8000-%012d", n), Title: title, FirstReleaseDate: "1959-08-17"},
		LabelInfo:    []mb.LabelInfo{{CatalogNumber: "CK " + strconv.Itoa(n)}},
	}
	m := mb.Medium{Position: 1, Format: "CD", TrackCount: len(titles)}
	for i, t := range titles {
		length := 400
		m.Tracks = append(m.Tracks, mb.Track{
			ID: fmt.Sprintf("rt-%d-%d", n, i+1), Position: i + 1, Number: strconv.Itoa(i + 1), Title: t, Length: &length,
			Recording: mb.Recording{ID: fmt.Sprintf("rec-%d", i+1), Title: t},
		})
	}
	r.Media = []mb.Medium{m}
	return r
}

// file builds an album file from alternating tag names and values.
func file(name string, kv ...string) inspect.File {
	t := map[string][]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		t[kv[i]] = append(t[kv[i]], kv[i+1])
	}
	return inspect.File{
		Name: name, AudioID: audioID(name), Tags: t, Values: meta.FromTags(t),
		Audio: tags.Audio{Format: "FLAC", Length: 400 * time.Millisecond},
	}
}

func album(files ...inspect.File) *inspect.Album {
	return &inspect.Album{Dir: dir, Files: files}
}

// applied returns the album and turnip.toml as they are after a plan is
// applied, as the executor writes them.
func applied(a *inspect.Album, disk []byte, p *tag.Plan) (*inspect.Album, []byte) {
	out := &inspect.Album{Dir: a.Dir, Other: a.Other}
	for _, f := range a.Files {
		for _, e := range p.Edits {
			if e.Name == f.Name {
				f.Tags = e.Change.Apply(f.Tags)
				f.Values = meta.FromTags(f.Tags)
			}
		}
		out.Files = append(out.Files, f)
	}
	if p.Intent != nil {
		disk = p.Intent
	}
	return out, disk
}

// assertIdempotent applies a plan and plans again with the same request:
// the second plan must change nothing.
func assertIdempotent(t *testing.T, in tag.Input, p *tag.Plan) {
	t.Helper()
	a, disk := applied(in.Album, in.Disk, p)
	in.Album, in.Disk, in.Text = a, disk, disk
	in.Was, in.HasWas = in.Target.Release, true
	in.Raw, in.Refresh, in.Keep = nil, false, nil
	if in.Target.Source == tag.FromFlag || in.Target.Source == tag.FromLocal || in.Target.Source == tag.FromTags {
		in.Target.Source = tag.FromIntent
	}
	if in.Target.Release != "" {
		in.Prior = nil
	}
	again, err := tag.Make(in)
	assert.NoError(t, err)
	assert.False(t, again.Changes(), "second plan changes things:\n%s", screen(again))
}

func screen(p *tag.Plan) string {
	var b strings.Builder
	review.Render(&b, &p.Screen, review.Options{})
	return b.String()
}

// golden compares out with testdata/name, rewriting it with -update.
func golden(t *testing.T, name, out string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		assert.NoError(t, os.MkdirAll("testdata", 0o755))
		assert.NoError(t, os.WriteFile(path, []byte(out), 0o644))
	}
	want, err := os.ReadFile(path)
	assert.NoError(t, err)
	assert.Equal(t, string(want), out)
}
