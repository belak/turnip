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

// Measurer measures files together, in album mode or each alone.
type Measurer interface {
	Measure(ctx context.Context, files []string, album bool) ([]rsgain.Result, error)
}

// Load reads the cached measurements for keys; a missing or unreadable
// entry is left out, to be measured again.
func Load(c cache.Cache, keys []string) (map[string]Measurement, error) {
	out := map[string]Measurement{}
	for _, k := range keys {
		var m Measurement
		ok, err := c.GetJSON(Path(k), &m)
		if err != nil {
			return nil, err
		}
		if ok && m.Tracks != nil {
			out[k] = m
		}
	}
	return out, nil
}

// Executor measures and writes gain plans.
type Executor struct {
	Cache  cache.Cache
	RSGain Measurer
	Writer *retag.Writer
}

// Measure takes a plan's measurements, stores each in the cache, and
// returns in with them added. The files are only read.
func (e *Executor) Measure(ctx context.Context, in Input, p *Plan) (Input, error) {
	measured := maps.Clone(in.Measured)
	if measured == nil {
		measured = map[string]Measurement{}
	}
	byName := map[string]inspect.File{}
	for _, f := range in.Album.Files {
		byName[f.Name] = f
	}
	for _, j := range p.Measure {
		paths := make([]string, len(j.Files))
		for i, name := range j.Files {
			paths[i] = filepath.Join(in.Album.Dir, name)
		}
		res, err := e.RSGain.Measure(ctx, paths, j.Album)
		if err != nil {
			return in, fmt.Errorf("measure ReplayGain: %w", err)
		}
		if j.Album {
			m := Measurement{Settings: rsgain.Settings(true), Tracks: map[string]Value{},
				Album: &Value{Gain: res[0].AlbumGain, Peak: res[0].AlbumPeak}}
			for i, name := range j.Files {
				m.Tracks[byName[name].AudioID] = Value{Gain: res[i].TrackGain, Peak: res[i].TrackPeak}
			}
			if err := e.Cache.PutJSON(Path(j.Key), m); err != nil {
				return in, err
			}
			measured[j.Key] = m
			continue
		}
		for i, name := range j.Files {
			id := byName[name].AudioID
			key := Key([]string{id}, false)
			m := Measurement{Settings: rsgain.Settings(false), Tracks: map[string]Value{
				id: {Gain: res[i].TrackGain, Peak: res[i].TrackPeak},
			}}
			if err := e.Cache.PutJSON(Path(key), m); err != nil {
				return in, err
			}
			measured[key] = m
		}
	}
	in.Measured = measured
	return in, nil
}

// Apply measures what the plan needs, plans again, and writes the tags.
func (e *Executor) Apply(ctx context.Context, in Input, p *Plan) (*Plan, error) {
	if len(p.Measure) > 0 {
		var err error
		if in, err = e.Measure(ctx, in, p); err != nil {
			return p, err
		}
		p = Make(in)
	}
	return p, e.Writer.Apply(ctx, in.Album.Dir, p.Edits)
}
