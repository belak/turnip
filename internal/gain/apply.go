package gain

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"

	"github.com/belak/turnip/internal/cache"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/rsgain"
)

// Measurer measures files together in album mode, or each alone.
type Measurer interface {
	Measure(ctx context.Context, files []string, m rsgain.Mode) ([]rsgain.Result, error)
}

// Load reads the cached measurements Needs lists into in.Measured; a
// missing or unreadable entry is left out, to be measured again.
func Load(c cache.Cache, in Input) (Input, error) {
	out := map[string]Measurement{}
	for _, k := range Needs(in) {
		var m Measurement
		ok, err := c.GetJSON(Path(k), &m)
		if err != nil {
			return in, err
		}
		if ok && m.Tracks != nil {
			out[k] = m
		}
	}
	in.Measured = out
	return in, nil
}

// Executor measures and writes gain plans.
type Executor struct {
	Cache  cache.Cache
	RSGain Measurer
	Writer *retag.Writer
}

// Measure takes a plan's measurements, stores each in the cache, and
// plans again with them. The files are only read.
func (e *Executor) Measure(ctx context.Context, p *Plan) (*Plan, error) {
	in := p.in
	measured := maps.Clone(in.Measured)
	if measured == nil {
		measured = map[string]Measurement{}
	}
	byName := map[string]inspect.File{}
	for _, f := range in.Album.Files {
		byName[f.Name] = f
	}
	for _, j := range p.Measure {
		e.Writer.Report("measuring ReplayGain for %s…", plural(len(j.Files), "track", "tracks"))
		paths := make([]string, len(j.Files))
		for i, name := range j.Files {
			paths[i] = filepath.Join(in.Album.Dir, name)
		}
		res, err := e.RSGain.Measure(ctx, paths, j.Mode)
		if err != nil {
			return p, fmt.Errorf("measure ReplayGain: %w", err)
		}
		if j.Mode == rsgain.Album {
			m := Measurement{Settings: rsgain.Settings(rsgain.Album), Tracks: map[string]Value{},
				Album: &Value{Gain: res[0].AlbumGain, Peak: res[0].AlbumPeak}}
			for i, name := range j.Files {
				m.Tracks[byName[name].AudioID] = Value{Gain: res[i].TrackGain, Peak: res[i].TrackPeak}
			}
			if err := e.Cache.PutJSON(Path(j.Key), m); err != nil {
				return p, err
			}
			measured[j.Key] = m
			continue
		}
		for i, name := range j.Files {
			id := byName[name].AudioID
			key := Key([]string{id}, rsgain.Track)
			m := Measurement{Settings: rsgain.Settings(rsgain.Track), Tracks: map[string]Value{
				id: {Gain: res[i].TrackGain, Peak: res[i].TrackPeak},
			}}
			if err := e.Cache.PutJSON(Path(key), m); err != nil {
				return p, err
			}
			measured[key] = m
		}
	}
	in.Measured = measured
	return Make(in), nil
}

// Apply measures what the plan needs, plans again, and writes the tags.
// It returns how many files it wrote.
func (e *Executor) Apply(ctx context.Context, p *Plan) (int, error) {
	if len(p.Measure) > 0 {
		var err error
		if p, err = e.Measure(ctx, p); err != nil {
			return 0, err
		}
	}
	return e.Writer.Apply(ctx, p.Dir, p.Edits)
}
