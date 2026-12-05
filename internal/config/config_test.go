package config_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alecthomas/assert/v2"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/meta"
)

func TestDefault(t *testing.T) {
	cfg := config.Default()

	assert.Equal(t, "", cfg.Paths.Root)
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
	assert.Equal(t, meta.TagFields(), cfg.Tags.Fields)
	assert.Equal(t, config.FeaturedInArtist, cfg.Tags.FeaturedArtists)
	assert.Equal(t, config.Art{
		EmbedMax:    1024,
		JPEGQuality: 90,
		CoverNames:  []string{"cover", "front", "art", "album", "folder"},
	}, cfg.Art)
	assert.Equal(t, config.MusicBrainz{
		Contact:           "https://forgejo.elwert.cloud/belak/turnip",
		DurationTolerance: config.Duration(3 * time.Second),
	}, cfg.MB)
	assert.Equal(t, config.Helpers{FLAC: "flac", FLACArgs: []string{"-8"}, RSGain: "rsgain", LAME: "lame"}, cfg.Helpers)
	assert.Equal(t, config.Import{IncludeSidecars: []string{"**"}, ExcludeSidecars: []string{"*.m3u", "*.m3u8"}}, cfg.Import)
}

func TestParseEmptyIsDefault(t *testing.T) {
	cfg, err := config.Parse(nil)
	assert.NoError(t, err)
	assert.Equal(t, config.Default(), cfg)
}

func TestParseReplacesLists(t *testing.T) {
	cfg, err := config.Parse([]byte(`
[paths]
root = "/music"
[[paths.replace]]
pattern = 'x'
with = "y"
[tags]
fields = ["title", "album", "albumartist", "genre"]
[musicbrainz]
duration_tolerance = "1m30s"
`))
	assert.NoError(t, err)
	assert.Equal(t, "/music", cfg.Paths.Root)
	assert.Equal(t, []config.Replace{{Pattern: "x", With: "y"}}, cfg.Paths.Replace)
	assert.Equal(t, config.Default().Paths.Album, cfg.Paths.Album)
	assert.Equal(t, []string{"title", "album", "albumartist", "genre"}, cfg.Tags.Fields)
	assert.Equal(t, config.Duration(90*time.Second), cfg.MB.DurationTolerance)
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"unknown key", "[profiles.mp3]\nroot = \"/x\"\n", "unknown keys: profiles"},
		{"unknown mirror key", "[mirrors.default]\nroot = \"/x\"\nformat = \"opus\"\n", "unknown keys: mirrors.default.format"},
		{"mirror without root", "[mirrors.car]\nart = \"none\"\n", "mirrors.car.root: must be set"},
		{"mirror art", "[mirrors.car]\nroot = \"/x\"\nart = \"folder\"\n", `mirrors.car.art: must be "embed", "file", "both", or "none", not "folder"`},
		{"mirror art_max", "[mirrors.car]\nroot = \"/x\"\nart_max = -1\n", "mirrors.car.art_max: must be positive"},
		{"mirror lame args", "[mirrors.car]\nroot = \"/x\"\nlame = [\"-V0\", \"-s\", \"44.1\"]\n", "mirrors.car.lame: -s: turnip sets"},
		{"old schema key", "schema = 1\n", "unknown keys: schema"},
		{"bad regexp", "[[paths.replace]]\npattern = '('\nwith = ''\n", "paths.replace[0].pattern"},
		{"no components", "[paths]\nalbum = []\n", "paths.album: needs at least one component"},
		{"unknown field", "[tags]\nfields = [\"title\", \"album\", \"albumartist\", \"mood\"]\n", `tags.fields: unknown field "mood"`},
		{"unwritable field", "[tags]\nfields = [\"title\", \"album\", \"albumartist\", \"rg_track_gain\"]\n", "tags.fields: rg_track_gain has no tag of its own that tag writes"},
		{"year has no tag", "[tags]\nfields = [\"title\", \"album\", \"albumartist\", \"year\"]\n", "tags.fields: year has no tag"},
		{"required field left out", "[tags]\nfields = [\"title\", \"album\"]\n", "tags.fields: must include albumartist"},
		{"duplicate", "[tags]\nfields = [\"title\", \"album\", \"albumartist\", \"title\"]\n", "tags.fields: title is listed twice"},
		{"featured artists", "[tags]\nfeatured_artists = \"album\"\n", `tags.featured_artists: must be "artist", "title", or "none", not "album"`},
		{"art quality", "[art]\njpeg_quality = 0\n", "art.jpeg_quality: must be between 1 and 100"},
		{"bad glob", "[import]\ninclude_sidecars = [\"[\"]\n", "import.include_sidecars"},
		{"bad duration", "[musicbrainz]\nduration_tolerance = \"3\"\n", "missing unit in duration"},
		{"negative duration", "[musicbrainz]\nduration_tolerance = \"-1s\"\n", "musicbrainz.duration_tolerance: must not be negative"},
		{"empty helper", "[helpers]\nflac = \"\"\n", "helpers.flac: must not be empty"},
		{"flac args", "[helpers]\nflac_args = [\"-8\", \"-o\", \"x\"]\n", "helpers.flac_args: -o: turnip sets"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := config.Parse([]byte(c.doc))
			assert.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
		})
	}
}

func TestMirrors(t *testing.T) {
	cfg, err := config.Parse([]byte(`
[mirrors.default]
root = "/mnt/player"

[mirrors.car]
root = "/mnt/usb"
lame = ["-V", "2"]
art = "none"
art_max = 300
`))
	assert.NoError(t, err)
	m, err := cfg.Mirror(config.DefaultMirror)
	assert.NoError(t, err)
	assert.Equal(t, config.Mirror{Root: "/mnt/player", LAME: []string{"-V", "0"}, Art: config.ArtEmbed, ArtMax: 500}, m)
	m, err = cfg.Mirror("car")
	assert.NoError(t, err)
	assert.Equal(t, config.Mirror{Root: "/mnt/usb", LAME: []string{"-V", "2"}, Art: config.ArtNone, ArtMax: 300}, m)

	_, err = cfg.Mirror("phone")
	assert.EqualError(t, err, `no mirror "phone"; the config has car, default`)
	_, err = config.Default().Mirror(config.DefaultMirror)
	assert.EqualError(t, err, `no mirror "default": the config has no [mirrors.default]`)
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.toml")

	cfg, err := config.Load(missing, true)
	assert.NoError(t, err)
	assert.Equal(t, config.Default(), cfg)

	_, err = config.Load(missing, false)
	assert.Error(t, err)

	t.Setenv("HOME", dir)
	path := filepath.Join(dir, "config.toml")
	assert.NoError(t, os.WriteFile(path, []byte("[paths]\nroot = \"~/music\"\n"), 0o644))
	cfg, err = config.Load(path, false)
	assert.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "music"), cfg.Paths.Root)

	assert.NoError(t, os.WriteFile(path, []byte("[paths]\nroot = \"~/music\"\n[mirrors.default]\nroot = \"~/mp3\"\n"), 0o644))
	cfg, err = config.Load(path, false)
	assert.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "mp3"), cfg.Mirrors["default"].Root)

	for _, root := range []string{"~/music/mp3", "~", "mp3"} {
		assert.NoError(t, os.WriteFile(path, []byte("[paths]\nroot = \"~/music\"\n[mirrors.default]\nroot = \""+root+"\"\n"), 0o644))
		_, err = config.Load(path, false)
		assert.Error(t, err, root)
		assert.Contains(t, err.Error(), "mirrors.default.root", root)
	}

	assert.NoError(t, os.WriteFile(path, []byte("[paths]\nroot = 1\n"), 0o644))
	_, err = config.Load(path, false)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), path)
}

func TestExpandHome(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	for in, want := range map[string]string{
		"~":        "/home/me",
		"~/music":  "/home/me/music",
		"~other/x": "~other/x",
		"/music":   "/music",
		"":         "",
	} {
		got, err := config.ExpandHome(in)
		assert.NoError(t, err)
		assert.Equal(t, want, got, in)
	}
}
