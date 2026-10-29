package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"
)

func TestDefaultPortsBeetsRules(t *testing.T) {
	cfg := Default()

	assert.Equal(t, SchemaVersion, cfg.Schema)
	assert.Equal(t, []string{"CD", "Digital Media|File", "Vinyl"}, cfg.Match.Media)
	assert.Equal(t, []string{"US", "GB|UK", "Europe"}, cfg.Match.Countries)
	assert.Equal(t, Duration(90*24*time.Hour), cfg.MB.RefreshAfter)
	assert.True(t, cfg.Analysis.ReplayGain)
	assert.Equal(t, 3, len(cfg.Paths.Album))

	// The 11 beets replace rules in order, then the 8 built-ins.
	var patterns []string
	for _, r := range cfg.Paths.Replace {
		patterns = append(patterns, r.Pattern)
	}
	assert.Equal(t, []string{
		`[\x{2018}\x{2019}]`, `[\x{201c}\x{201d}]`, `\s*::\s*`, `\s*:\s*`,
		`[<>\?\*\|]`, `\"`, `[\\/]`, `^\.`, `\.$`, `[\x00-\x1f]`, `\s+$`,
		`[\\/]`, `^\.`, `[\x00-\x1f]`, `[<>:"\?\*\|]`, `\.$`, `\s+$`, `^\s+`, `^-`,
	}, patterns)

	assert.Equal(t, Art{
		EmbedMax:    1024,
		JPEGQuality: 90,
		CoverNames:  []string{"cover", "front", "art", "album", "folder"},
	}, cfg.Art)
	assert.Equal(t, Sidecars{
		Enable:  true,
		Include: []string{"**"},
		Exclude: []string{"*.m3u", "*.m3u8"},
	}, cfg.Sidecars)
}

func TestParseMinimal(t *testing.T) {
	cfg, err := Parse([]byte("schema = 1\n[library]\nmaster = \"/music\"\n"))
	assert.NoError(t, err)
	assert.Equal(t, "/music", cfg.Library.Master)
	assert.Equal(t, Default().Paths, cfg.Paths)
}

func TestParseListsReplaceDefaults(t *testing.T) {
	cfg, err := Parse([]byte(`
schema = 1
[library]
master = "/music"
[[paths.replace]]
pattern = 'x'
with = "y"
`))
	assert.NoError(t, err)
	assert.Equal(t, []Replace{{Pattern: "x", With: "y"}}, cfg.Paths.Replace)
	assert.Equal(t, Default().Paths.Album, cfg.Paths.Album)
}

func TestParseMirrorDefaults(t *testing.T) {
	cfg, err := Parse([]byte(`
schema = 1
[library]
master = "/music"
[mirrors.mp3]
root = "/mp3"
[mirrors.car]
root = "/car"
format = "flac"
art = ["cover"]
include = ["Miles Davis/**"]
`))
	assert.NoError(t, err)
	assert.Equal(t, Mirror{
		Root: "/mp3", Format: "mp3", Encoder: []string{"-V0"},
		Art: []string{"cover", "embedded"}, ArtMax: 512,
	}, cfg.Mirrors["mp3"])
	assert.Equal(t, Mirror{
		Root: "/car", Format: "flac", Encoder: []string{"-V0"},
		Art: []string{"cover"}, ArtMax: 512, Include: []string{"Miles Davis/**"},
	}, cfg.Mirrors["car"])
	assert.Equal(t, []Root{
		{Key: "library.master", Path: "/music"},
		{Key: "mirrors.car.root", Path: "/car"},
		{Key: "mirrors.mp3.root", Path: "/mp3"},
	}, cfg.Roots())
}

func TestParseRefreshAfter(t *testing.T) {
	for doc, want := range map[string]time.Duration{
		`"30d"`:   30 * 24 * time.Hour,
		`"36h"`:   36 * time.Hour,
		`"1h30m"`: 90 * time.Minute,
	} {
		cfg, err := Parse([]byte("schema = 1\n[library]\nmaster = \"/m\"\n[musicbrainz]\nrefresh_after = " + doc + "\n"))
		assert.NoError(t, err)
		assert.Equal(t, Duration(want), cfg.MB.RefreshAfter)
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct {
		name string
		doc  string
		want string
	}{
		{"missing schema", "[library]\nmaster = \"/m\"\n", "schema: required"},
		{"wrong schema", "schema = 2\n", "unsupported version 2"},
		{"unknown key", "schema = 1\n[library]\nmaster = \"/m\"\nmastr = \"/x\"\n", "unknown keys: library.mastr"},
		{"unknown table", "schema = 1\n[library]\nmaster = \"/m\"\n[bogus]\nx = 1\n", "unknown keys: bogus"},
		{"syntax", "schema = 1\n[library\n", "line 2"},
		{"type", "schema = 1\n[library]\nmaster = 3\n", "line 3"},
		{"no master", "schema = 1\n", "library.master: required"},
		{"no mirror root", "schema = 1\n[library]\nmaster = \"/m\"\n[mirrors.mp3]\n", "mirrors.mp3.root: required"},
		{"mirror format", "schema = 1\n[library]\nmaster = \"/m\"\n[mirrors.mp3]\nroot = \"/x\"\nformat = \"ogg\"\n", "mirrors.mp3.format"},
		{"mirror art", "schema = 1\n[library]\nmaster = \"/m\"\n[mirrors.mp3]\nroot = \"/x\"\nart = [\"back\"]\n", "mirrors.mp3.art"},
		{"mirror glob", "schema = 1\n[library]\nmaster = \"/m\"\n[mirrors.mp3]\nroot = \"/x\"\nexclude = [\"[\"]\n", "mirrors.mp3.exclude"},
		{"profiles removed", "schema = 1\n[library]\nmaster = \"/m\"\n[profiles.mp3]\nroot = \"/x\"\n", "unknown keys: profiles"},
		{"aliases removed", "schema = 1\n[library]\nmaster = \"/m\"\n[[paths.artist_aliases]]\nmatch = 'x'\nfolder = \"y\"\n", "unknown keys: paths.artist_aliases"},
		{"bad replace regexp", "schema = 1\n[library]\nmaster = \"/m\"\n[[paths.replace]]\npattern = '['\n", "paths.replace[0].pattern"},
		{"no components", "schema = 1\n[library]\nmaster = \"/m\"\n[paths]\nalbum = []\n", "paths.album"},
		{"bad glob", "schema = 1\n[library]\nmaster = \"/m\"\n[sidecars]\ninclude = ['[']\n", "sidecars.include"},
		{"bad quality", "schema = 1\n[library]\nmaster = \"/m\"\n[art]\njpeg_quality = 101\n", "art.jpeg_quality"},
		{"policy removed", "schema = 1\n[library]\nmaster = \"/m\"\n[policy]\nfeatured_artists = false\n", "unknown keys: policy"},
		{"cache hours removed", "schema = 1\n[library]\nmaster = \"/m\"\n[musicbrainz]\ncache_hours = 1\n", "unknown keys: musicbrainz.cache_hours"},
		{"refresh after", "schema = 1\n[library]\nmaster = \"/m\"\n[musicbrainz]\nrefresh_after = \"soon\"\n", "invalid duration"},
		{"master_max removed", "schema = 1\n[library]\nmaster = \"/m\"\n[art]\nmaster_max = 1\n", "unknown keys: art.master_max"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.doc))
			assert.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
		})
	}
}

func TestLoadMissing(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "config.toml"))
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "config not found")
}

func TestCheckRoots(t *testing.T) {
	dir := t.TempDir()
	master := filepath.Join(dir, "master")
	mp3 := filepath.Join(dir, "mp3")
	file := filepath.Join(dir, "file")
	link := filepath.Join(dir, "link")
	for _, d := range []string{master, mp3, filepath.Join(master, "inner")} {
		assert.NoError(t, os.MkdirAll(d, 0o755))
	}
	assert.NoError(t, os.WriteFile(file, nil, 0o644))
	assert.NoError(t, os.Symlink(master, link))

	tests := []struct {
		name  string
		roots []string
		want  []string
	}{
		{"disjoint", []string{master, mp3}, nil},
		{"equal", []string{master, master}, []string{"overlap"}},
		{"inside", []string{master, filepath.Join(master, "inner")}, []string{"overlap"}},
		{"containing", []string{filepath.Join(master, "inner"), master}, []string{"overlap"}},
		{"through symlink", []string{master, link}, []string{"overlap"}},
		{"relative", []string{"music", mp3}, []string{"not an absolute path"}},
		{"missing", []string{filepath.Join(dir, "nope"), mp3}, []string{"no such file"}},
		{"not a directory", []string{file, mp3}, []string{"not a directory"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			roots := []Root{{Key: "library.master", Path: tt.roots[0]}, {Key: "mirrors.mp3.root", Path: tt.roots[1]}}
			errs := CheckRoots(roots)
			assert.Equal(t, len(tt.want), len(errs), "%v", errs)
			for i, want := range tt.want {
				assert.Contains(t, errs[i].Error(), want)
			}
		})
	}

	t.Run("sibling with shared prefix is disjoint", func(t *testing.T) {
		other := master + "2"
		assert.NoError(t, os.Mkdir(other, 0o755))
		errs := CheckRoots([]Root{{Key: "a", Path: master}, {Key: "b", Path: other}})
		assert.Equal(t, 0, len(errs), "%v", errs)
	})
}
