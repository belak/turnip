// Package config loads and validates Turnip's TOML configuration: strict
// TOML decoded over the built-in defaults.
package config

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/belak/turnip/internal/glob"
	"github.com/belak/turnip/internal/meta"
)

//go:embed default.toml
var defaultTOML []byte

// Config is the decoded configuration.
type Config struct {
	Paths   Paths       `toml:"paths"`
	Tags    Tags        `toml:"tags"`
	Art     Art         `toml:"art"`
	MB      MusicBrainz `toml:"musicbrainz"`
	Helpers Helpers     `toml:"helpers"`
	Import  Import      `toml:"import"`
}

// Paths holds the library root, the path expressions, and their
// post-processing rules.
type Paths struct {
	// Root is where rename, fix, and import put albums; "" when unset.
	// Load expands a leading ~.
	Root    string    `toml:"root"`
	Album   []string  `toml:"album"`
	ASCII   bool      `toml:"ascii"`
	Replace []Replace `toml:"replace"`
}

// Replace is one ordered path-component replacement.
type Replace struct {
	Pattern string `toml:"pattern"`
	With    string `toml:"with"`
}

// Regexp compiles the replacement pattern.
func (r Replace) Regexp() (*regexp.Regexp, error) {
	return regexp.Compile(r.Pattern)
}

// Tags lists the fields tag writes, the keep list: every other tag is
// removed. FeaturedArtists says where a track's featured artists go:
// FeaturedInArtist, as MusicBrainz credits them, FeaturedInTitle, or
// FeaturedNone.
type Tags struct {
	Fields          []string `toml:"fields"`
	FeaturedArtists string   `toml:"featured_artists"`
}

// Places for featured artists.
const (
	FeaturedInArtist = meta.FeaturedInArtist
	FeaturedInTitle  = meta.FeaturedInTitle
	FeaturedNone     = meta.FeaturedNone
)

// Art holds cover art policy. The cover file keeps its original image;
// EmbedMax bounds the copy embedded in tracks.
type Art struct {
	EmbedMax    int      `toml:"embed_max"`
	JPEGQuality int      `toml:"jpeg_quality"`
	CoverNames  []string `toml:"cover_names"`
}

// MusicBrainz configures the web service client and comparing an album
// with its releases.
type MusicBrainz struct {
	// Contact is named in the User-Agent, as MusicBrainz asks.
	Contact string `toml:"contact"`
	// DurationTolerance is how far a file's duration may be from its
	// release track's before the screen flags it and search ranks the
	// release lower.
	DurationTolerance Duration `toml:"duration_tolerance"`
}

// Duration is a duration written as a string time.ParseDuration reads,
// such as "3s".
type Duration time.Duration

// UnmarshalText parses the duration.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// Helpers names the helper programs: a name looked up on PATH, or a path.
type Helpers struct {
	FLAC   string `toml:"flac"`
	RSGain string `toml:"rsgain"`
	LAME   string `toml:"lame"`
}

// Import is how import treats a rip: whether it removes what it copied
// (--move and --copy decide for one run), and which non-audio files it
// copies, by glob over paths relative to the album directory.
type Import struct {
	Move            bool     `toml:"move"`
	IncludeSidecars []string `toml:"include_sidecars"`
	ExcludeSidecars []string `toml:"exclude_sidecars"`
}

// Default returns the built-in configuration.
func Default() *Config {
	var cfg Config
	if err := decodeStrict(defaultTOML, &cfg); err != nil {
		panic(fmt.Sprintf("config: invalid built-in default: %v", err))
	}
	cfg.Tags.Fields = meta.TagFields()
	return &cfg
}

// DefaultPath returns $XDG_CONFIG_HOME/turnip/config.toml.
func DefaultPath() (string, error) {
	dir, err := XDGDir("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "turnip", "config.toml"), nil
}

// XDGDir returns the directory an XDG base directory variable names, or
// fallback under the home directory when it is unset or relative.
func XDGDir(env, fallback string) (string, error) {
	if dir := os.Getenv(env); filepath.IsAbs(dir) {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, fallback), nil
}

// Load reads the config file at path over the built-in default. A missing
// file is the default when optional is set, and an error otherwise.
func Load(path string, optional bool) (*Config, error) {
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist) && optional:
		data = nil
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("config not found at %s", path)
	case err != nil:
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if cfg.Paths.Root, err = ExpandHome(cfg.Paths.Root); err != nil {
		return nil, fmt.Errorf("%s: paths.root: %w", path, err)
	}
	return cfg, nil
}

// ExpandHome replaces a leading ~ with the home directory.
func ExpandHome(path string) (string, error) {
	rest, ok := strings.CutPrefix(path, "~")
	if !ok || (rest != "" && !strings.HasPrefix(rest, "/")) {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return home + rest, nil
}

// Parse decodes a config document over the built-in default and validates
// it.
func Parse(data []byte) (*Config, error) {
	cfg := Default()
	if err := decodeStrict(data, cfg); err != nil {
		return nil, err
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func decodeStrict(data []byte, cfg *Config) error {
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(cfg); err != nil {
		return describeDecodeError(err)
	}
	return nil
}

func describeDecodeError(err error) error {
	var strict *toml.StrictMissingError
	if errors.As(err, &strict) {
		keys := make([]string, 0, len(strict.Errors))
		for _, e := range strict.Errors {
			keys = append(keys, strings.Join(e.Key(), "."))
		}
		return fmt.Errorf("unknown keys: %s", strings.Join(keys, ", "))
	}
	var decode *toml.DecodeError
	if errors.As(err, &decode) {
		row, col := decode.Position()
		return fmt.Errorf("line %d, column %d: %s", row, col, decode.Error())
	}
	return err
}

func (c *Config) validate() error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}
	globs := func(key string, patterns []string) {
		for _, p := range patterns {
			if err := glob.Validate(p); err != nil {
				add("%s: %w", key, err)
			}
		}
	}

	if len(c.Paths.Album) == 0 {
		add("paths.album: needs at least one component")
	}
	for i, r := range c.Paths.Replace {
		if _, err := r.Regexp(); err != nil {
			add("paths.replace[%d].pattern: %w", i, err)
		}
	}

	seen := map[string]bool{}
	for _, name := range c.Tags.Fields {
		f, ok := meta.Lookup(name)
		switch {
		case !ok:
			add("tags.fields: unknown field %q", name)
		case !f.Writable():
			add("tags.fields: %s has no tag of its own that tag writes", name)
		case seen[name]:
			add("tags.fields: %s is listed twice", name)
		}
		seen[name] = true
	}
	for _, f := range meta.Fields() {
		if f.Required && !slices.Contains(c.Tags.Fields, f.Name) {
			add("tags.fields: must include %s", f.Name)
		}
	}
	if f := c.Tags.FeaturedArtists; !meta.ValidFeatured(f) {
		add("tags.featured_artists: must be %q, %q, or %q, not %q", FeaturedInArtist, FeaturedInTitle, FeaturedNone, f)
	}

	if c.Art.EmbedMax <= 0 {
		add("art.embed_max: must be positive")
	}
	if c.Art.JPEGQuality < 1 || c.Art.JPEGQuality > 100 {
		add("art.jpeg_quality: must be between 1 and 100")
	}
	if c.MB.DurationTolerance < 0 {
		add("musicbrainz.duration_tolerance: must not be negative")
	}
	if c.Helpers.FLAC == "" {
		add("helpers.flac: must not be empty")
	}
	if c.Helpers.RSGain == "" {
		add("helpers.rsgain: must not be empty")
	}
	if c.Helpers.LAME == "" {
		add("helpers.lame: must not be empty")
	}

	globs("import.include_sidecars", c.Import.IncludeSidecars)
	globs("import.exclude_sidecars", c.Import.ExcludeSidecars)

	return errors.Join(errs...)
}
