// Package rsgain measures ReplayGain 2 with the rsgain helper in scan-only
// mode. It never lets rsgain write tags; Turnip writes them itself.
package rsgain

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Target is the ReplayGain 2 reference loudness in LUFS.
const Target = -18

// SettingsKey identifies the album-mode measurement settings. Stored
// analysis with a different key is stale.
const SettingsKey = "rsgain rg2 -18lufs sample-peak album"

// Settings identifies the measurement settings of a mode: album gain, or
// each track alone.
func Settings(album bool) string {
	if album {
		return SettingsKey
	}
	return "rsgain rg2 -18lufs sample-peak track"
}

// ErrSilentAlbum reports an album in which rsgain measured no loudness at
// all. An entirely silent album is almost certainly a bad rip, so it is
// refused rather than given a made-up gain.
var ErrSilentAlbum = errors.New("every track is silent (rsgain measured no loudness); this is probably a bad rip")

// Result is one track's measurement. Gains are in dB and peaks are linear
// sample peaks.
type Result struct {
	TrackGain float64
	TrackPeak float64
	AlbumGain float64
	AlbumPeak float64
}

// Args returns the rsgain arguments for an album's files: custom mode,
// album gain when album is set, scan only (-s s), tab-delimited output,
// quiet.
func Args(files []string, album bool) []string {
	args := []string{"custom"}
	if album {
		args = append(args, "--album")
	}
	args = append(args, "--tagmode=s", "--loudness="+strconv.Itoa(Target), "--output", "--quiet", "--")
	return append(args, files...)
}

// Measure runs rsgain from PATH in album mode; see Helper.Measure.
func Measure(ctx context.Context, files []string) ([]Result, error) {
	return Helper{}.Measure(ctx, files, true)
}

// Helper runs the rsgain helper. Its zero value runs rsgain from PATH.
type Helper struct {
	// Path is the rsgain binary: a name looked up on PATH, or a path.
	Path string
}

// Measure runs rsgain over one album's files, in order, and returns one
// result per file: with album gain when album is set, else each track's
// own, with the album fields zero. The files are never modified.
func (h Helper) Measure(ctx context.Context, files []string, album bool) ([]Result, error) {
	if len(files) == 0 {
		return nil, nil
	}
	bin := h.Path
	if bin == "" {
		bin = "rsgain"
	}
	cmd := exec.CommandContext(ctx, bin, Args(files, album)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("rsgain: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return Parse(&stdout, files, album)
}

// Parse reads rsgain's tab-delimited output: a header, one row per file in
// argument order, then in album mode an Album row.
func Parse(r io.Reader, files []string, album bool) ([]Result, error) {
	cr := csv.NewReader(r)
	cr.Comma = '\t'
	cr.LazyQuotes = true
	cr.FieldsPerRecord = -1
	rows, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("parse rsgain output: %w", err)
	}
	if len(rows) == 0 {
		return nil, errors.New("rsgain printed nothing")
	}

	header := rows[0]
	gainCol, peakCol := -1, -1
	for i, h := range header {
		switch strings.TrimSpace(h) {
		case "Gain (dB)":
			gainCol = i
		case "Peak":
			peakCol = i
		}
	}
	if header[0] != "Filename" || gainCol < 0 || peakCol < 0 {
		return nil, fmt.Errorf("unexpected rsgain header %q", strings.Join(header, "\t"))
	}
	body := rows[1:]
	want := len(files)
	if album {
		want++
	}
	if len(body) != want {
		return nil, fmt.Errorf("rsgain reported %d rows for %d files", len(body), len(files))
	}

	parse := func(row []string, label string) (gain, peak float64, err error) {
		if len(row) <= max(gainCol, peakCol) {
			return 0, 0, fmt.Errorf("short rsgain row for %s", label)
		}
		gain, err = parseNumber(row[gainCol])
		if err != nil {
			return 0, 0, fmt.Errorf("%s gain: %w", label, err)
		}
		peak, err = parseNumber(row[peakCol])
		if err != nil {
			return 0, 0, fmt.Errorf("%s peak: %w", label, err)
		}
		return gain, peak, nil
	}

	out := make([]Result, len(files))
	for i, f := range files {
		row := body[i]
		if row[0] != filepath.Base(f) {
			return nil, fmt.Errorf("rsgain row %d is %q, want %q", i+1, row[0], filepath.Base(f))
		}
		gain, peak, err := parse(row, filepath.Base(f))
		if err != nil {
			return nil, err
		}
		out[i] = Result{TrackGain: gain, TrackPeak: peak}
	}
	if !album {
		if silent(out) {
			return nil, ErrSilentAlbum
		}
		return out, nil
	}

	row := body[len(body)-1]
	if row[0] != "Album" {
		return nil, fmt.Errorf("rsgain output has no Album row")
	}
	albumGain, albumPeak, err := parse(row, "album")
	if err != nil {
		if silent(out) {
			return nil, ErrSilentAlbum
		}
		return nil, err
	}
	for i := range out {
		out[i].AlbumGain, out[i].AlbumPeak = albumGain, albumPeak
	}
	return out, nil
}

// silent reports whether every track measured a zero peak, which is how
// rsgain reports silence (with a 0 dB track gain).
func silent(results []Result) bool {
	for _, r := range results {
		if r.TrackPeak != 0 {
			return false
		}
	}
	return true
}

func parseNumber(s string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
		return 0, fmt.Errorf("not a finite number: %q (silent audio?)", s)
	}
	return v, nil
}

// FormatGain formats a gain for a REPLAYGAIN_*_GAIN tag.
func FormatGain(db float64) string {
	return strconv.FormatFloat(math.Round(db*100)/100+0, 'f', 2, 64) + " dB"
}

// FormatPeak formats a peak for a REPLAYGAIN_*_PEAK tag.
func FormatPeak(peak float64) string {
	return strconv.FormatFloat(peak, 'f', 6, 64)
}
