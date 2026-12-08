package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/fix"
	"github.com/belak/turnip/internal/importer"
	"github.com/belak/turnip/internal/inspect"
	"github.com/belak/turnip/internal/retag"
	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/rsgain"
	"github.com/belak/turnip/internal/snapshot"
	"github.com/belak/turnip/internal/tag"
)

// fixSnapshotVersion is part of every fix snapshot's settings: changing
// how fix plans bumps it, so every album is planned again.
const fixSnapshotVersion = 2

type fixLibOpts struct {
	root                      string
	jobs                      int
	refresh, full, noCompress bool
	approval
}

// fixTarget is one album of a library-wide fix: where it is, the name the
// screen and its snapshot know it by, and the screen that was approved.
type fixTarget struct {
	dir, name string
	screen    review.Album
}

// errNoRelease leaves out an album fix cannot plan without asking.
var errNoRelease = errors.New("no release in the tags or turnip.toml; run turnip tag DIR to choose one")

// fixLibrary is fix over many albums: every album under the paths, the
// root's without any, with one screen for all of them.
func (a *app) fixLibrary(ctx context.Context, args []string, o fixLibOpts) error {
	cfg, _, err := a.loadConfig()
	if err != nil {
		return err
	}
	root, err := libraryRoot(o.root, cfg.Paths.Root)
	if err != nil {
		return err
	}
	dirs, untracked, err := fixDirs(root, args)
	if err != nil {
		return err
	}
	base, err := a.newSession(cfg)
	if err != nil {
		return err
	}
	var compress []string
	if !o.noCompress {
		compress = cfg.Helpers.FLACArgs
	}
	store := snapshot.Store{Cache: base.cache, Dir: "fix", Settings: fixSettings(cfg, root, compress)}
	name := func(dir string) string {
		if rel, err := filepath.Rel(root, dir); err == nil && importer.Under(root, dir) {
			return filepath.ToSlash(rel)
		}
		return dir
	}

	lib := review.Library{Header: "fix", From: root, To: root}
	for _, dir := range untracked {
		lib.Warnings = append(lib.Warnings, name(dir)+": no turnip.toml, so skipped; turnip tag adopts it")
	}
	var targets []fixTarget
	err = a.withFirstProgress(func(p *progress) error {
		p.Step("read", plural(len(dirs), "album", "albums"), len(dirs))
		for _, dir := range dirs {
			if err := ctx.Err(); err != nil {
				return err
			}
			p.Item(name(dir))
			snap, err := snapshot.Take(dir)
			if err != nil {
				return err
			}
			if !o.full && !o.refresh {
				if old, ok, err := store.Get(name(dir)); err == nil && ok && old.Equal(snap) {
					lib.UpToDate++
					continue
				}
			}
			fp, err := a.planFixAlbum(ctx, base, dir, root, o.refresh, compress)
			if err != nil {
				lib.Albums = append(lib.Albums, review.LibraryAlbum{Name: name(dir), Errors: []string{problem(err)}})
				continue
			}
			s := fp.plan.Screen
			for _, w := range s.Warnings {
				lib.Warnings = append(lib.Warnings, name(dir)+": "+w)
			}
			switch {
			case len(fp.plan.Errors) > 0:
				lib.Albums = append(lib.Albums, review.LibraryAlbum{Name: name(dir), Errors: fp.plan.Errors, Screen: &s})
			case fp.plan.Changes():
				lib.Albums = append(lib.Albums, review.LibraryAlbum{Name: name(dir), Summary: fixSummary(fp.plan), Screen: &s})
				targets = append(targets, fixTarget{dir: dir, name: name(dir), screen: s})
			default:
				lib.UpToDate++
				if len(s.Warnings) == 0 {
					if err := store.Put(name(dir), snap); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return failureErr(err)
	}
	lib.Steps = fixSteps(lib.Albums)

	// What is up to date: the one path given, else the root.
	at := root
	if len(args) == 1 {
		at, _ = inspect.Dir(args[0])
	}
	err = a.runReview(ctx, &reviewLoop{
		view: func() (screen, bool) { return libraryScreen{&lib, at, "not fixed"}, len(targets) > 0 },
		apply: func(ctx context.Context) error {
			var failed []error
			fixed := 0
			err := a.withProgress(func(p *progress) error {
				// One album shows its own steps; several, a line each.
				var steps retag.Progress = p
				if len(targets) > 1 {
					p.Step("fix", plural(len(targets), "album", "albums"), len(targets))
					steps = nil
				}
				for _, t := range targets {
					if ctx.Err() != nil {
						return retag.ErrInterrupted
					}
					if steps == nil {
						p.Item(t.name)
					}
					to, err := a.applyFixAlbum(ctx, base, t, root, compress, o.jobs, steps)
					if errors.Is(err, retag.ErrInterrupted) || ctx.Err() != nil {
						return retag.ErrInterrupted
					}
					if err != nil {
						failed = append(failed, fmt.Errorf("%s: %w", t.name, err))
						continue
					}
					fixed++
					snap, err := snapshot.Take(to)
					if err == nil {
						err = store.Put(name(to), snap)
					}
					if err != nil {
						a.warn("%s: %v", name(to), err)
					}
				}
				return nil
			})
			fmt.Fprintf(a.stdout, "%s: %s fixed\n", root, plural(fixed, "album", "albums"))
			for _, f := range failed {
				a.warn("%v", f)
			}
			if err != nil {
				return err
			}
			if len(failed) > 0 {
				return fmt.Errorf("%s not fixed", plural(len(failed), "album", "albums"))
			}
			return nil
		},
	}, o.approval)
	// Albums left out for errors fail the run, once the others are done.
	skipped := 0
	for _, al := range lib.Albums {
		if len(al.Errors) > 0 {
			skipped++
		}
	}
	if skipped > 0 && (err == nil || errors.Is(err, errPending)) {
		return failureErr(fmt.Errorf("%s not fixed", plural(skipped, "album", "albums")))
	}
	return err
}

// fixDirs lists the albums the paths name: each path that is an album, and
// every album below each, and the directories with audio but no
// turnip.toml, which are untracked. No path is the root.
func fixDirs(root string, args []string) (albums, untracked []string, err error) {
	if len(args) == 0 {
		args = []string{root}
	}
	for _, arg := range args {
		dir, err := inspect.Dir(arg)
		if err != nil {
			return nil, nil, usageErr(err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, nil, usageErr(err)
		}
		var names []string
		for _, e := range entries {
			if !e.IsDir() {
				names = append(names, e.Name())
			}
		}
		found := slices.ContainsFunc(names, inspect.IsAudio)
		switch {
		case inspect.IsAlbum(names):
			albums = append(albums, dir)
		case found:
			untracked = append(untracked, dir)
		}
		below, notTracked, err := inspect.Albums(dir)
		if err != nil {
			return nil, nil, failureErr(err)
		}
		for _, rel := range below {
			albums = append(albums, filepath.Join(dir, filepath.FromSlash(rel)))
		}
		for _, rel := range notTracked {
			untracked = append(untracked, filepath.Join(dir, filepath.FromSlash(rel)))
		}
		if !found && len(below) == 0 && len(notTracked) == 0 {
			return nil, nil, usageErr(fmt.Errorf("%s: no albums", dir))
		}
	}
	slices.Sort(albums)
	slices.Sort(untracked)
	return slices.Compact(albums), slices.Compact(untracked), nil
}

// fixSettings is everything a fix plan depends on besides the album's
// files, for its snapshots.
func fixSettings(cfg *config.Config, root string, compress []string) string {
	data, err := json.Marshal(struct {
		Version   int
		Root      string
		Paths     config.Paths
		Tags      config.Tags
		Art       config.Art
		Tolerance time.Duration
		Compress  []string
	}{fixSnapshotVersion, root, cfg.Paths, cfg.Tags, cfg.Art, time.Duration(cfg.MB.DurationTolerance), compress})
	if err != nil {
		panic(err) // plain values always marshal
	}
	return string(data)
}

// planFixAlbum plans fix for one album without asking anything: an album
// with no release to tag against is errNoRelease.
func (a *app) planFixAlbum(ctx context.Context, base *session, dir, root string, refresh bool, compress []string) (*fixPlanner, error) {
	s := *base
	if err := s.read(ctx, dir); err != nil {
		return nil, err
	}
	if err := s.readIntent(); err != nil {
		return nil, err
	}
	if _, _, ok := tag.Choose(tag.Request{}, s.cur, s.album); !ok {
		return nil, errNoRelease
	}
	tp, err := a.newTagPlanner(ctx, &s, tag.Request{}, refresh)
	if err != nil {
		return nil, err
	}
	return s.newFixPlanner(ctx, tp, root, fix.Standalone, compress)
}

// applyFixAlbum plans an album again and applies the plan if its screen
// is the one approved, returning where the album ends up. steps, when
// set, hears the apply's steps.
func (a *app) applyFixAlbum(ctx context.Context, base *session, t fixTarget, root string, compress []string, jobs int, steps retag.Progress) (string, error) {
	fp, err := a.planFixAlbum(ctx, base, t.dir, root, false, compress)
	if err != nil {
		return "", err
	}
	if !sameScreen(fp.plan.Screen, t.screen) {
		return "", errors.New("changed since it was reviewed; nothing was applied, run fix again")
	}
	ex := &fix.Executor{
		Writer: &retag.Writer{FLAC: fp.s.flac, Progress: steps},
		Cache:  fp.s.cache,
		RSGain: rsgain.Helper{Path: fp.s.cfg.Helpers.RSGain},
		Jobs:   jobs,
	}
	if _, err := ex.Apply(ctx, fp.plan); err != nil {
		return "", err
	}
	return fp.plan.Rename.To, nil
}

// sameScreen reports whether two plans of one album show the same
// changes. The lines naming the release are left out, as one planned with
// --refresh says so, and so are the steps: an album fixed before this one
// can leave less to do, measuring or compressing the same audio.
func sameScreen(a, b review.Album) bool {
	a.Lines, b.Lines = nil, nil
	a.Steps, b.Steps = nil, nil
	return reflect.DeepEqual(a, b)
}

// fixSummary is an album's line on the library screen: what changes, then
// the steps that are not tag writes.
func fixSummary(p *fix.Plan) string {
	var parts []string
	for _, part := range strings.Split(review.Summary(&p.Screen), ", ") {
		if !strings.HasSuffix(part, " track") && !strings.HasSuffix(part, " tracks") {
			parts = append(parts, part)
		}
	}
	if len(p.Gain.Measure) > 0 {
		parts = append(parts, "measure replaygain")
	} else if p.Gain.Changes() {
		parts = append(parts, "replaygain")
	}
	if p.Art.Changes() {
		parts = append(parts, "cover")
	}
	if n := len(p.Compress.Jobs); n > 0 {
		parts = append(parts, "compress "+plural(n, "file", "files"))
	}
	if len(parts) == 0 {
		return "tags"
	}
	return strings.Join(parts, ", ")
}

// fixPhases are fix's step phases in the order it takes them.
var fixPhases = []string{"measure", "write", "compress", "rename", "move"}

// fixSteps totals the albums' steps by phase, counting albums.
func fixSteps(albums []review.LibraryAlbum) []review.Step {
	counts := map[string]int{}
	for _, a := range albums {
		if len(a.Errors) > 0 || a.Screen == nil {
			continue
		}
		seen := map[string]bool{}
		for _, st := range a.Screen.Steps {
			if !seen[st.Phase] {
				seen[st.Phase] = true
				counts[st.Phase]++
			}
		}
	}
	phases := slices.Clone(fixPhases)
	for phase := range counts {
		if !slices.Contains(phases, phase) {
			phases = append(phases, phase)
		}
	}
	var out []review.Step
	for _, phase := range phases {
		if n := counts[phase]; n > 0 {
			out = append(out, review.Step{Phase: phase, Action: "in " + plural(n, "album", "albums")})
		}
	}
	return out
}

// problem is an error as an album's line says it.
func problem(err error) string {
	if ee, ok := errors.AsType[*exitError](err); ok {
		return ee.err.Error()
	}
	return err.Error()
}
