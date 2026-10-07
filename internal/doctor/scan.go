package doctor

import (
	"context"
	"fmt"
	"strconv"

	"github.com/belak/turnip/internal/apply"
	"github.com/belak/turnip/internal/catalog"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/fsafe"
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
// Turnip. It never imports, retags, or deletes. It replaces the findings
// of the previous scan.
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

	// Record what was found even when interrupted.
	ctx = context.WithoutCancel(ctx)
	err = d.Tx(ctx, func(q *dbq.Queries) error {
		if err := q.DeleteScanFindings(ctx); err != nil {
			return err
		}
		for _, f := range res.Findings {
			if err := q.InsertScanFinding(ctx, dbq.InsertScanFindingParams{Kind: f.Kind, Path: f.Path, Detail: f.Detail}); err != nil {
				return err
			}
		}
		if err := q.SetSetting(ctx, dbq.SetSettingParams{Key: db.SettingScanAt, Value: catalog.Now()}); err != nil {
			return err
		}
		return q.SetSetting(ctx, dbq.SetSettingParams{Key: db.SettingScanComplete, Value: strconv.FormatBool(res.Complete)})
	})
	if err != nil {
		return nil, fmt.Errorf("record scan: %w", err)
	}
	return res, nil
}
