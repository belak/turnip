package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/query"
)

func (a *app) forgetCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("forget").SetParent(parent)
	var m modeFlags
	m.register(flags)
	return &ff.Command{
		Name:      "forget",
		Usage:     "turnip forget [--dry-run | --apply] QUERY",
		ShortHelp: "untrack albums; their files stay",
		LongHelp: "Removes the selected albums from the catalog: accepted MusicBrainz\n" +
			"snapshots, import snapshots, pins, analysis, import source records,\n" +
			"and applied state. Files are never touched. The albums'\n" +
			"directories are listed as uncatalogued by status, for manual deletion\n" +
			"or an in-place import. forget runs while the config gate is blocked,\n" +
			"so an album with lost files can be dropped and reconcile can finish.\n\n" + query.Help,
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			if len(args) != 1 {
				return usageErr(errors.New("forget needs one QUERY; quote it"))
			}
			md, err := a.resolve(m)
			if err != nil {
				return err
			}
			return a.forget(ctx, md, args[0])
		},
	}
}

func (a *app) forget(ctx context.Context, md mode, src string) error {
	q, err := query.Compile(src)
	if err != nil {
		return usageErr(err)
	}
	// Forget writes only the catalog, so the config gate does not apply.
	s, err := a.openWriter(ctx, writerOpts{})
	if err != nil {
		return err
	}
	defer s.Close()

	all, err := catalog.Load(ctx, s.db.Q)
	if err != nil {
		return failureErr(err)
	}
	selected, err := selectAlbums(s.policy, all, q)
	if err != nil {
		return usageErr(err)
	}
	if len(selected) == 0 {
		fmt.Fprintln(a.stdout, "no changes (no albums match)")
		return nil
	}

	for _, al := range selected {
		m, _ := s.policy.Meta(al)
		year := ""
		if m.Year != 0 {
			year = fmt.Sprintf(" (%d)", m.Year)
		}
		source := "as-is"
		if al.Release != nil {
			source = "mb:" + al.Release.ID
		}
		if al.Source != "" {
			source += ", imported from " + al.Source
		}
		fmt.Fprintf(a.stdout, "== %s\n   %s%s, %s, %s\n", dash(al.Dir()), dash(m.Album), year, dash(m.AlbumArtist), source)
		fmt.Fprintf(a.stdout, "  forget    %d track(s), %d other file(s), %d pin(s); the files stay in place\n\n",
			len(al.Tracks), len(al.Assets), len(al.Pins))
	}

	switch md {
	case dryRun:
		return nil
	case interactive:
		ok := a.confirm(fmt.Sprintf("Forget %d album(s)?", len(selected)))
		if ctx.Err() != nil {
			a.warn("interrupted; nothing forgotten")
			return failureErr(errPartial)
		}
		if !ok {
			fmt.Fprintln(a.stdout, "nothing forgotten")
			return nil
		}
	}

	if err := forgetAlbums(context.WithoutCancel(ctx), s, selected); err != nil {
		return failureErr(err)
	}
	fmt.Fprintf(a.stdout, "forgot %d album(s); their files are uncatalogued\n", len(selected))
	return nil
}

// forgetAlbums deletes albums and everything recorded about them in one
// transaction. Scan findings for their files are replaced by an
// uncatalogued finding per album directory, so status lists them.
func forgetAlbums(ctx context.Context, s *session, albums []*catalog.Album) error {
	findings, err := s.db.Q.ListScanFindings(ctx)
	if err != nil {
		return err
	}
	return s.db.Tx(ctx, func(q *dbq.Queries) error {
		for _, al := range albums {
			dirs := albumDirs(s.policy, al)
			files := map[string]bool{}
			for dir := range dirs {
				files[dir] = true
			}
			for _, t := range al.Tracks {
				files[t.Row.Path] = true
			}
			for _, as := range al.Assets {
				files[as.Path] = true
			}
			for _, f := range findings {
				if f.Root == config.MasterKind && files[f.Path] {
					if err := q.DeleteScanFinding(ctx, f.ID); err != nil {
						return fmt.Errorf("drop scan finding: %w", err)
					}
				}
			}
			if err := q.DeleteAlbum(ctx, al.Row.ID); err != nil {
				return fmt.Errorf("forget %s: %w", al.Dir(), err)
			}
			for _, dir := range slices.Sorted(maps.Keys(dirs)) {
				if err := q.InsertScanFinding(ctx, dbq.InsertScanFindingParams{
					Root: config.MasterKind, Kind: "uncatalogued", Path: dir, Detail: "forgotten; " + strconv.Itoa(dirs[dir]) + " audio file(s)",
				}); err != nil {
					return fmt.Errorf("record %s as uncatalogued: %w", dir, err)
				}
			}
		}
		return nil
	})
}

// discDirName is a whole directory name such as "CD1" or "Disc 2".
var discDirName = regexp.MustCompile(`(?i)^(cd|disc|disk)\s*\d+$`)

// albumDirs returns the directories holding an album's tracks, with the
// track count of each: its album directory, or, after an interrupted
// move left tracks in two places, each of them. A track still in the
// CD1/Disc 2-style subdirectory it was imported from counts toward the
// parent. Only a whole-name match counts, so an album directory such as
// "CD1 Records (2000)" is never taken for a disc.
func albumDirs(pol catalog.Policy, al *catalog.Album) map[string]int {
	desired := pol.Desired(al).Paths.Tracks
	out := map[string]int{}
	for i, t := range al.Tracks {
		dir := filepath.Dir(t.Row.Path)
		if t.Import.Disc != 0 && t.Row.Path != desired[i] && discDirName.MatchString(filepath.Base(dir)) && filepath.Dir(dir) != "." {
			dir = filepath.Dir(dir)
		}
		out[dir]++
	}
	return out
}
