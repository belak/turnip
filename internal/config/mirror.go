package config

// Mirror is a derived tree built from the library. Only internal/mirror,
// which v2 removes, still uses it; the config no longer has mirrors.
type Mirror struct {
	Root    string   `toml:"root"`
	Format  string   `toml:"format"`
	Encoder []string `toml:"encoder"`
	Art     []string `toml:"art"`
	ArtMax  int      `toml:"art_max"`
	Include []string `toml:"include"`
	Exclude []string `toml:"exclude"`
}

// Mirror formats and art outputs.
const (
	FormatMP3   = "mp3"
	FormatFLAC  = "flac"
	ArtCover    = "cover"
	ArtEmbedded = "embedded"
)
