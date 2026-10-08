package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/belak/turnip/internal/apply"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/roots"
	"github.com/belak/turnip/internal/scan"
)

// Finding is one result of a scan.
type Finding struct {
	Kind   string
	Path   string
	Detail string
}

// ScanResult is what a scan found.
type ScanResult struct {
	Findings []Finding
	// Complete is false when part of the scope could not be read or the
	// scan was interrupted; missing files are then not recorded.
	Complete bool
	Errs     []error
	Files    int
}

// Scan walks scope (an absolute directory inside the master root),
// refreshes the observations of catalogued files there, and records
// uncatalogued album directories, missing files, and files changed outside
// Turnip. It never imports, retags, or deletes. Record stores the
// findings.
func Scan(ctx context.Context, d *db.DB, root fsafe.Root, scope string) (*ScanResult, error) {
	albums, err := catalog.Load(ctx, d.Q)
	if err != nil {
		return nil, err
	}
	res := &ScanResult{Complete: true}
	scopeRel, _ := root.Rel(scope)
	inScope := func(rel string) bool {
		return scopeRel == "" || rel == scopeRel || len(rel) > len(scopeRel) && rel[:len(scopeRel)+1] == scopeRel+"/"
	}

	walk := scan.Walk(scope)
	if len(walk.Errs) > 0 {
		res.Complete = false
		res.Errs = append(res.Errs, walk.Errs...)
	}
	known := map[string]bool{}
	for _, a := range albums {
		for _, t := range a.Tracks {
			known[t.Row.Path] = true
		}
	}
	for _, sa := range walk.Albums {
		rel, ok := root.Rel(sa.Dir)
		if !ok {
			rel = "."
		}
		n := 0
		for _, tr := range sa.Tracks {
			if r, _ := root.Rel(tr.Path); !known[r] {
				n++
			}
		}
		if n > 0 {
			res.Findings = append(res.Findings, Finding{Kind: "uncatalogued", Path: rel, Detail: strconv.Itoa(n) + " audio file(s)"})
		}
	}
	for _, dir := range walk.Nested {
		rel, _ := root.Rel(dir)
		res.Findings = append(res.Findings, Finding{Kind: "uncatalogued", Path: rel, Detail: "audio below an album directory"})
	}
	for _, dir := range walk.Unsupported {
		rel, _ := root.Rel(dir)
		res.Findings = append(res.Findings, Finding{Kind: "uncatalogued", Path: rel, Detail: "unsupported disc layout"})
	}

	var missing []Finding
	for _, a := range albums {
		for _, t := range a.Tracks {
			if !inScope(t.Row.Path) {
				continue
			}
			if ctx.Err() != nil {
				res.Complete = false
				break
			}
			res.Files++
			obs, err := apply.ObserveTrack(root, t, t.Row.Path, false)
			if err != nil {
				res.Complete = false
				res.Errs = append(res.Errs, fmt.Errorf("%s: %w", t.Row.Path, err))
				continue
			}
			if obs.Missing {
				missing = append(missing, Finding{Kind: "missing", Path: t.Row.Path})
				continue
			}
			if obs.Fresh {
				if err := d.Q.UpdateTrackObserved(ctx, dbq.UpdateTrackObservedParams{
					ObservedSize: obs.Size, ObservedMtime: obs.Mtime, ObservedTags: catalog.EncodeTags(obs.Tags),
					ObservedArt: obs.Art, ObservedAudio: obs.Audio, ObservedAt: catalog.Now(), ID: t.Row.ID,
				}); err != nil {
					return nil, err
				}
			}
			applied, err := catalog.DecodeTags(t.Row.AppliedTags)
			if err != nil {
				return nil, err
			}
			switch {
			case obs.AudioMismatch:
				res.Findings = append(res.Findings, Finding{Kind: "changed", Path: t.Row.Path, Detail: "audio replaced"})
			case obs.Art != t.Row.AppliedArt || !catalog.SameTags(obs.Tags, applied):
				res.Findings = append(res.Findings, Finding{Kind: "changed", Path: t.Row.Path, Detail: "tags"})
			}
		}
		for _, as := range a.Assets {
			if !inScope(as.Path) || ctx.Err() != nil {
				continue
			}
			res.Files++
			obs, err := apply.ObserveAsset(root, as, as.Path, false)
			if err != nil {
				res.Complete = false
				res.Errs = append(res.Errs, fmt.Errorf("%s: %w", as.Path, err))
				continue
			}
			switch {
			case obs.Missing:
				missing = append(missing, Finding{Kind: "missing", Path: as.Path})
			case obs.Hash != as.Hash:
				res.Findings = append(res.Findings, Finding{Kind: "changed", Path: as.Path, Detail: "content"})
			}
		}
	}
	if ctx.Err() != nil {
		res.Complete = false
	}
	if res.Complete {
		res.Findings = append(res.Findings, missing...)
	}

	return res, nil
}

// Record replaces each scanned root's findings with its result's, and
// records the scan's time and whether it was complete: every root it was
// meant to cover was scanned in full. It runs even after an interrupted
// scan, so what was found is kept.
func Record(ctx context.Context, d *db.DB, results map[string]*ScanResult, complete bool) error {
	ctx = context.WithoutCancel(ctx)
	err := d.Tx(ctx, func(q *dbq.Queries) error {
		for root, res := range results {
			complete = complete && res.Complete
			if err := q.DeleteRootScanFindings(ctx, root); err != nil {
				return err
			}
			for _, f := range res.Findings {
				if err := q.InsertScanFinding(ctx, dbq.InsertScanFindingParams{Root: root, Kind: f.Kind, Path: f.Path, Detail: f.Detail}); err != nil {
					return err
				}
			}
		}
		if err := q.SetSetting(ctx, dbq.SetSettingParams{Key: db.SettingScanAt, Value: catalog.Now()}); err != nil {
			return err
		}
		return q.SetSetting(ctx, dbq.SetSettingParams{Key: db.SettingScanComplete, Value: strconv.FormatBool(complete)})
	})
	if err != nil {
		return fmt.Errorf("record scan: %w", err)
	}
	return nil
}

// ScanProfile walks scope (an absolute directory inside a profile root)
// and checks the profile's owned outputs there: files no output owns are
// uncatalogued, owned outputs missing or changed are reported, and an
// unchanged output whose stat changed has its stat refreshed. Pending
// outputs are interrupted work, not missing files. It never encodes or
// deletes.
func ScanProfile(ctx context.Context, d *db.DB, profile string, root fsafe.Root, scope string) (*ScanResult, error) {
	outputs, err := d.Q.ListOutputs(ctx, profile)
	if err != nil {
		return nil, err
	}
	res := &ScanResult{Complete: true}
	scopeRel, _ := root.Rel(scope)
	inScope := func(rel string) bool {
		return scopeRel == "" || rel == scopeRel || strings.HasPrefix(rel, scopeRel+"/")
	}
	owned := map[string]bool{}
	for _, o := range outputs {
		owned[o.Path] = true
	}
	_ = filepath.WalkDir(scope, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			res.Complete = false
			res.Errs = append(res.Errs, err)
			if e != nil && e.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if ctx.Err() != nil {
			res.Complete = false
			return filepath.SkipAll
		}
		rel, ok := root.Rel(path)
		if !ok {
			return nil
		}
		if e.IsDir() {
			if rel == roots.StateDir {
				return filepath.SkipDir
			}
			return nil
		}
		if !owned[rel] {
			res.Findings = append(res.Findings, Finding{Kind: "uncatalogued", Path: rel, Detail: "not owned by Turnip"})
		}
		return nil
	})

	var missing []Finding
	for _, o := range outputs {
		if !inScope(o.Path) || o.State != "applied" {
			continue
		}
		if ctx.Err() != nil {
			res.Complete = false
			break
		}
		res.Files++
		abs, err := root.Abs(o.Path)
		if err != nil {
			res.Findings = append(res.Findings, Finding{Kind: "changed", Path: o.Path, Detail: err.Error()})
			continue
		}
		info, err := os.Lstat(abs)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			missing = append(missing, Finding{Kind: "missing", Path: o.Path})
			continue
		case err != nil:
			res.Complete = false
			res.Errs = append(res.Errs, err)
			continue
		case !info.Mode().IsRegular():
			res.Findings = append(res.Findings, Finding{Kind: "changed", Path: o.Path, Detail: "not a regular file"})
			continue
		case info.Size() == o.Size && info.ModTime().UnixNano() == o.Mtime:
			continue
		}
		h, _, err := fsafe.Hash(abs)
		if err != nil {
			res.Complete = false
			res.Errs = append(res.Errs, err)
			continue
		}
		if h != o.Hash {
			res.Findings = append(res.Findings, Finding{Kind: "changed", Path: o.Path, Detail: "content"})
			continue
		}
		if err := d.Q.UpdateOutputVerified(ctx, dbq.UpdateOutputVerifiedParams{
			Path: o.Path, Mtime: info.ModTime().UnixNano(), ObservedAt: catalog.Now(), ID: o.ID,
		}); err != nil {
			return nil, err
		}
	}
	if ctx.Err() != nil {
		res.Complete = false
	}
	if res.Complete {
		res.Findings = append(res.Findings, missing...)
	}
	return res, nil
}
