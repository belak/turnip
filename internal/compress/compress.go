// Package compress is the compress stage: it plans encoding an album's
// FLAC files again with the configured flac arguments, each kept only if
// it comes out smaller. The audio, tags, and pictures stay as they are.
// Lossy files are left alone.
//
// FLAC does not record how a file was compressed, so a cache entry, keyed
// by the audio identity and the arguments, records the size of the audio
// frames a file settled on. A file whose audio is that size is left alone
// without encoding it again; losing the cache costs one trial encode per
// file.
package compress

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/flac"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/meta"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
)

// Entry is one cache entry: the settings and the size of the audio frames
// a file of that audio settled on with them.
type Entry struct {
	Settings  string `json:"settings"`
	AudioSize int64  `json:"audio_size"`
}

// Settings names the encoder arguments: "flac -8".
func Settings(args []string) string { return strings.Join(append([]string{"flac"}, args...), " ") }

// Key is the cache key for audio encoded with args.
func Key(audioID string, args []string) string {
	sum := sha256.Sum256([]byte(Settings(args) + "\n" + audioID))
	return hex.EncodeToString(sum[:])
}

// Path is the cache entry for a key.
func Path(key string) string { return filepath.Join("compress", key+".json") }

// Input is everything a compress plan depends on.
type Input struct {
	Album *inspect.Album
	Args  []string
	// AudioSizes holds the size of each file's audio frames, by name.
	AudioSizes map[string]int64
	// Checked holds the cache entries Load found, by key.
	Checked map[string]Entry
}

// Load reads what Make needs: each file's audio size, from its metadata
// block headers, and the cache entries for its audio.
func Load(c cache.Cache, in Input) (Input, error) {
	in.AudioSizes = map[string]int64{}
	in.Checked = map[string]Entry{}
	for _, f := range flacs(in.Album) {
		off, err := flac.AudioOffset(in.Album.Path(f))
		if err != nil {
			return in, err
		}
		in.AudioSizes[f.Name] = f.Size - off
		key := Key(f.AudioID, in.Args)
		var e Entry
		ok, err := c.GetJSON(Path(key), &e)
		if err != nil {
			return in, err
		}
		if ok && e.Settings == Settings(in.Args) {
			in.Checked[key] = e
		}
	}
	return in, nil
}

// Job is one file to encode again.
type Job struct {
	Name    string
	AudioID string
	// AudioSize is the file's audio size when read, and Size and ModTime
	// its stat, to refuse a file that changed since.
	AudioSize int64
	Size      int64
	ModTime   int64
	Reason    string
}

// Plan is the compress stage's work for one album.
type Plan struct {
	Dir  string
	Args []string
	Jobs []Job
	// Settled counts the files already as the settings leave them.
	Settled int
	Screen  review.Album
}

// Changes reports whether applying the plan does anything.
func (p *Plan) Changes() bool { return len(p.Jobs) > 0 }

// Make plans which files to encode again: those the cache has no entry
// for, and those whose audio is not the size the entry records.
func Make(in Input) *Plan {
	a := in.Album
	p := &Plan{Dir: a.Dir, Args: in.Args}
	for _, f := range flacs(a) {
		size := in.AudioSizes[f.Name]
		e, ok := in.Checked[Key(f.AudioID, in.Args)]
		job := Job{Name: f.Name, AudioID: f.AudioID, AudioSize: size, Size: f.Size, ModTime: f.ModTime}
		switch {
		case !ok:
			job.Reason = "not checked with " + Settings(in.Args)
		case e.AudioSize != size:
			job.Reason = "audio changed since it was checked"
		default:
			p.Settled++
			continue
		}
		p.Jobs = append(p.Jobs, job)
	}
	screen(in, p)
	return p
}

func screen(in Input, p *Plan) {
	a := in.Album
	s := review.Album{From: a.Dir, To: a.Dir}
	if len(a.Files) > 0 {
		v := a.Files[0].Values
		var parts []string
		for _, x := range []string{v.Get("album"), v.Get("albumartist")} {
			if x != "" {
				parts = append(parts, x)
			}
		}
		s.Header = strings.Join(parts, " | ")
	}
	var total int64
	for _, size := range in.AudioSizes {
		total += size
	}
	s.Lines = append(s.Lines, fmt.Sprintf("%s of audio; %d of %s checked with %s",
		Bytes(total), p.Settled, retag.Files(len(flacs(a))), Settings(in.Args)))
	for _, i := range meta.Order(a.Values(), a.Names()) {
		f := a.Files[i]
		s.Tracks = append(s.Tracks, review.Track{From: f.Name, To: f.Name, Format: inspect.Format(f.Name), Length: f.Audio.Length})
	}
	var lines []string
	for _, j := range p.Jobs {
		lines = append(lines, j.Name+" ("+j.Reason+")")
	}
	if len(lines) > 0 {
		s.Sections = append(s.Sections, review.Section{Title: "COMPRESS", Lines: lines})
	}
	s.Steps = p.Steps()
	p.Screen = s
}

// Steps is the step that encodes the files again, if there are any.
func (p *Plan) Steps() []review.Step {
	if len(p.Jobs) == 0 {
		return nil
	}
	return []review.Step{{
		Phase:  "compress",
		Action: retag.Files(len(p.Jobs)) + " with " + Settings(p.Args),
		Lines:  []string{"each replaced only if smaller"},
	}}
}

// Restat takes each job's file stat again, for a plan applied after
// another write to the files, as fix's.
func (p *Plan) Restat() error {
	for i, j := range p.Jobs {
		path := filepath.Join(p.Dir, j.Name)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		size, err := audioSize(path)
		if err != nil {
			return err
		}
		p.Jobs[i].Size, p.Jobs[i].ModTime, p.Jobs[i].AudioSize = info.Size(), info.ModTime().UnixNano(), size
	}
	return nil
}

// flacs returns the album's FLAC files, the ones compress encodes.
func flacs(a *inspect.Album) []inspect.File {
	var out []inspect.File
	for _, f := range a.Files {
		if !inspect.IsLossy(f.Name) {
			out = append(out, f)
		}
	}
	return out
}

// Bytes formats a size in decimal units: "512 B", "3.4 MB", "1.2 GB".
func Bytes(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "kMGTPE"[exp])
}

// audioSize returns a file's audio size: its size past the metadata.
func audioSize(path string) (int64, error) {
	off, err := flac.AudioOffset(path)
	if err != nil {
		return 0, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Size() - off, nil
}
