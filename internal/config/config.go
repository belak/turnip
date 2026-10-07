// Package config loads and validates Turnip's TOML configuration.
package config

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// SchemaVersion is the only config schema this build understands.
const SchemaVersion = 1

//go:embed default.toml
var defaultTOML []byte

// Config is the decoded configuration.
type Config struct {
	Schema   int                `toml:"schema"`
	Library  Library            `toml:"library"`
	Match    Match              `toml:"match"`
	Policy   Policy             `toml:"policy"`
	Analysis Analysis           `toml:"analysis"`
	Paths    Paths              `toml:"paths"`
	Art      Art                `toml:"art"`
	Sidecars Sidecars           `toml:"sidecars"`
	Profiles map[string]Profile `toml:"profiles"`
}

// Library locates the master tree.
type Library struct {
	Master string `toml:"master"`
}

// Match holds MusicBrainz candidate preferences, earliest entries first.
type Match struct {
	Media     []string `toml:"media"`
	Countries []string `toml:"countries"`
}

// Policy holds house metadata rules.
type Policy struct {
	FeaturedInTitle string `toml:"featured_in_title"`
}

// Analysis controls loudness measurement.
type Analysis struct {
	ReplayGain bool `toml:"replaygain"`
}

// Paths holds the path expressions and their post-processing rules.
type Paths struct {
	Album         []string      `toml:"album"`
	ArtistAliases []ArtistAlias `toml:"artist_aliases"`
	Replace       []Replace     `toml:"replace"`
}

// ArtistAlias maps matching artist names to a folder name, for paths only.
type ArtistAlias struct {
	Match  string `toml:"match"`
	Folder string `toml:"folder"`
}

// Regexp compiles the alias pattern so it matches the whole value,
// case-insensitively.
func (a ArtistAlias) Regexp() (*regexp.Regexp, error) {
	return regexp.Compile(`(?i)^(?:` + a.Match + `)$`)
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

// Art holds cover art policy.
type Art struct {
	MasterMax   int      `toml:"master_max"`
	EmbedMax    int      `toml:"embed_max"`
	JPEGQuality int      `toml:"jpeg_quality"`
	CoverNames  []string `toml:"cover_names"`
}

// Sidecars holds the glob patterns for non-audio files in a rip.
type Sidecars struct {
	Copy    []string `toml:"copy"`
	Pair    []string `toml:"pair"`
	Exclude []string `toml:"exclude"`
}

// Profile is a derived output tree.
type Profile struct {
	Root        string   `toml:"root"`
	EncoderArgs []string `toml:"encoder_args"`
	ArtMax      int      `toml:"art_max"`
}

// Profile defaults, ported from the beets alternatives and convert config.
var (
	defaultEncoderArgs = []string{"-V0"}
	defaultArtMax      = 500
)

// Root is a configured tree that Turnip manages.
type Root struct {
	// Key is the config key that set it, e.g. "library.master".
	Key  string
	Path string
}

// Default returns the built-in configuration. Its master root is empty, so
// it does not validate on its own.
func Default() *Config {
	var cfg Config
	if err := decodeStrict(defaultTOML, &cfg); err != nil {
		panic(fmt.Sprintf("config: invalid built-in default: %v", err))
	}
	return &cfg
}

// DefaultPath returns $XDG_CONFIG_HOME/turnip/config.toml.
func DefaultPath() (string, error) {
	dir, err := xdgDir("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "turnip", "config.toml"), nil
}

// DefaultDatabasePath returns $XDG_DATA_HOME/turnip/turnip.db.
func DefaultDatabasePath() (string, error) {
	dir, err := xdgDir("XDG_DATA_HOME", filepath.Join(".local", "share"))
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "turnip", "turnip.db"), nil
}

func xdgDir(env, fallback string) (string, error) {
	if dir := os.Getenv(env); filepath.IsAbs(dir) {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, fallback), nil
}

// Load reads the config file at path over the built-in default and checks
// everything except the roots; see CheckRoots.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("config not found at %s", path)
	}
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	cfg, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// Parse decodes a config document over the built-in default and validates
// it, except for the roots.
func Parse(data []byte) (*Config, error) {
	// The file must state its own schema; the default's does not count.
	var probe struct {
		Schema *int `toml:"schema"`
	}
	if err := toml.Unmarshal(data, &probe); err != nil {
		return nil, describeDecodeError(err)
	}
	if probe.Schema == nil {
		return nil, fmt.Errorf("schema: required; set schema = %d", SchemaVersion)
	}
	if *probe.Schema != SchemaVersion {
		return nil, fmt.Errorf("schema: unsupported version %d (want %d)", *probe.Schema, SchemaVersion)
	}

	cfg := Default()
	if err := decodeStrict(data, cfg); err != nil {
		return nil, err
	}

	for name, p := range cfg.Profiles {
		if p.EncoderArgs == nil {
			p.EncoderArgs = append([]string(nil), defaultEncoderArgs...)
		}
		if p.ArtMax == 0 {
			p.ArtMax = defaultArtMax
		}
		cfg.Profiles[name] = p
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

	if c.Library.Master == "" {
		add("library.master: required")
	}
	for _, name := range slices.Sorted(maps.Keys(c.Profiles)) {
		if c.Profiles[name].Root == "" {
			add("profiles.%s.root: required", name)
		}
		if c.Profiles[name].ArtMax < 0 {
			add("profiles.%s.art_max: must be positive", name)
		}
	}

	if !strings.Contains(c.Policy.FeaturedInTitle, "{}") {
		add("policy.featured_in_title: must contain {}")
	}

	if len(c.Paths.Album) == 0 {
		add("paths.album: needs at least one component")
	}
	for i, a := range c.Paths.ArtistAliases {
		if a.Folder == "" {
			add("paths.artist_aliases[%d].folder: required", i)
		}
		if _, err := a.Regexp(); err != nil {
			add("paths.artist_aliases[%d].match: %w", i, err)
		}
	}
	for i, r := range c.Paths.Replace {
		if _, err := r.Regexp(); err != nil {
			add("paths.replace[%d].pattern: %w", i, err)
		}
	}

	if c.Art.MasterMax <= 0 {
		add("art.master_max: must be positive")
	}
	if c.Art.EmbedMax <= 0 {
		add("art.embed_max: must be positive")
	}
	if c.Art.JPEGQuality < 1 || c.Art.JPEGQuality > 100 {
		add("art.jpeg_quality: must be between 1 and 100")
	}

	for key, patterns := range map[string][]string{
		"sidecars.copy":    c.Sidecars.Copy,
		"sidecars.pair":    c.Sidecars.Pair,
		"sidecars.exclude": c.Sidecars.Exclude,
	} {
		for _, p := range patterns {
			if _, err := filepath.Match(p, ""); err != nil {
				add("%s: %q: %w", key, p, err)
			}
		}
	}

	return errors.Join(errs...)
}

// Roots lists the master root followed by each profile root, by name.
func (c *Config) Roots() []Root {
	roots := []Root{{Key: "library.master", Path: c.Library.Master}}
	for _, name := range slices.Sorted(maps.Keys(c.Profiles)) {
		roots = append(roots, Root{Key: "profiles." + name + ".root", Path: c.Profiles[name].Root})
	}
	return roots
}

// RootError is a problem with one configured root.
type RootError struct {
	Key string
	Err error
}

func (e *RootError) Error() string { return e.Key + ": " + e.Err.Error() }

func (e *RootError) Unwrap() error { return e.Err }

// CheckRoots reports roots that are not absolute, do not exist, are not
// directories, or overlap another root, one error per problem.
func CheckRoots(roots []Root) []*RootError {
	var errs []*RootError
	fail := func(key string, err error) {
		errs = append(errs, &RootError{Key: key, Err: err})
	}

	resolved := make([]string, len(roots))
	for i, r := range roots {
		if !filepath.IsAbs(r.Path) {
			fail(r.Key, fmt.Errorf("%q is not an absolute path", r.Path))
			continue
		}
		info, err := os.Stat(r.Path)
		if err != nil {
			fail(r.Key, err)
			continue
		}
		if !info.IsDir() {
			fail(r.Key, fmt.Errorf("%s is not a directory", r.Path))
			continue
		}
		real, err := filepath.EvalSymlinks(r.Path)
		if err != nil {
			fail(r.Key, err)
			continue
		}
		resolved[i] = real
	}

	for i := range roots {
		for j := i + 1; j < len(roots); j++ {
			if resolved[i] == "" || resolved[j] == "" {
				continue
			}
			if overlaps(resolved[i], resolved[j]) {
				fail(roots[j].Key, fmt.Errorf("overlaps %s: %s, %s",
					roots[i].Key, roots[j].Path, roots[i].Path))
			}
		}
	}
	return errs
}

// overlaps reports whether a and b are equal or one contains the other.
func overlaps(a, b string) bool {
	return a == b || isWithin(a, b) || isWithin(b, a)
}

// isWithin reports whether path is strictly inside dir. Both must be clean
// absolute paths.
func isWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
