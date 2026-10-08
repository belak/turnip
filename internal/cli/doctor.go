package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/peterbourgon/ff/v4"

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/doctor"
	"github.com/belak/turnip/internal/fsafe"
	"github.com/belak/turnip/internal/lock"
	"github.com/belak/turnip/internal/roots"
)

func (a *app) doctorCommand(parent *ff.FlagSet) *ff.Command {
	flags := ff.NewFlagSet("doctor").SetParent(parent)
	scanFlag := flags.Bool(0, "scan", "walk the roots (or PATH inside one) and record what changed")
	initRoot := flags.String(0, "init-root", "", "create or enroll the root marker of the configured root at `ROOT`")
	return &ff.Command{
		Name:      "doctor",
		Usage:     "turnip doctor [--scan [PATH]] [--init-root ROOT]",
		ShortHelp: "check helpers, roots, mounts, the lock, and the database",
		LongHelp: "Checks that flac, lame, and rsgain are on PATH and reports their\n" +
			"versions; that every configured root exists, no two overlap, and each\n" +
			"has a marker the catalog knows; NFS attribute-cache options; who holds\n" +
			"the writer lock; and the database's integrity and schema. Failed\n" +
			"root checks are reported rather than refusing to run.\n\n" +
			"--scan walks the master and each initialized profile root, or PATH\n" +
			"inside one, refreshes cached observations, and records uncatalogued\n" +
			"(in a profile, not owned by Turnip), missing, and changed files for\n" +
			"status. It never imports, retags, encodes, or deletes. An incomplete\n" +
			"scan records nothing as missing.\n\n" +
			"--init-root writes <ROOT>/.turnip/root.toml with a new root ID, or\n" +
			"enrolls an existing marker into a catalog that has no root of that\n" +
			"kind. ROOT must be a configured root. It refuses a second root of the\n" +
			"same kind.",
		Flags: flags,
		Exec: func(ctx context.Context, args []string) error {
			switch {
			case *initRoot != "" && (*scanFlag || len(args) > 0):
				return usageErr(errors.New("--init-root runs on its own"))
			case *initRoot != "":
				return a.initRoot(ctx, *initRoot)
			case len(args) > 1, len(args) == 1 && !*scanFlag:
				return usageErr(errors.New("doctor takes no arguments; PATH goes with --scan"))
			case *scanFlag:
				path := ""
				if len(args) == 1 {
					path = args[0]
				}
				return a.doctorScan(ctx, path)
			}
			return a.doctor(ctx)
		},
	}
}

func (a *app) doctor(ctx context.Context) error {
	cfg, cfgPath, err := a.loadConfig(false)
	if err != nil {
		return err
	}

	checks := []doctor.Check{{Kind: "config", Name: cfgPath, Detail: "valid"}}
	checks = append(checks, doctor.Roots(cfg.Roots())...)

	dbPath, dbErr := config.DefaultDatabasePath()
	var known []dbq.Root
	if dbErr == nil {
		if d, err := db.OpenExisting(ctx, dbPath); err == nil {
			known, _ = d.Q.ListRoots(ctx)
			d.Close()
		}
	}
	for _, r := range cfg.Roots() {
		if _, err := os.Stat(r.Path); err == nil {
			checks = append(checks, doctor.Marker(r, known))
		}
		if c, ok := doctor.NFS(r); ok {
			checks = append(checks, c)
		}
	}
	for _, name := range doctor.Helpers {
		checks = append(checks, doctor.Helper(ctx, name))
	}
	if dbErr != nil {
		checks = append(checks, doctor.Check{Kind: "database", Status: doctor.Fail, Detail: dbErr.Error()})
	} else {
		checks = append(checks, doctor.Database(ctx, dbPath), doctor.Schema(ctx, dbPath), doctor.Lock(lock.Path(dbPath)))
	}

	w := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	failed := 0
	for _, c := range checks {
		if c.Status == doctor.Fail {
			failed++
		}
		fmt.Fprintf(w, "%-4s\t%s\t%s\t%s\n", c.Status, c.Kind, c.Name, c.Detail)
	}
	if err := w.Flush(); err != nil {
		return err
	}

	if failed > 0 {
		fmt.Fprintf(a.stderr, "turnip: %d checks failed\n", failed)
		return failureErr(errPartial)
	}
	return nil
}

// openDoctorWriter takes the lock and opens the catalog, for the doctor
// actions that write.
func (a *app) openDoctorWriter(ctx context.Context) (*config.Config, *db.DB, *lock.Lock, error) {
	cfg, _, err := a.loadConfig(false)
	if err != nil {
		return nil, nil, nil, err
	}
	dbPath, err := config.DefaultDatabasePath()
	if err != nil {
		return nil, nil, nil, failureErr(err)
	}
	l, err := lock.Acquire(lock.Path(dbPath))
	if err != nil {
		return nil, nil, nil, failureErr(err)
	}
	d, err := db.Open(ctx, dbPath)
	if err != nil {
		_ = l.Release()
		return nil, nil, nil, failureErr(err)
	}
	return cfg, d, l, nil
}

func (a *app) initRoot(ctx context.Context, arg string) error {
	cfg, d, l, err := a.openDoctorWriter(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = l.Release() }()
	defer d.Close()

	target, err := resolveDir(arg)
	if err != nil {
		return usageErr(err)
	}
	var root *config.Root
	for _, r := range cfg.Roots() {
		if p, err := resolveDir(r.Path); err == nil && p == target {
			root = &r
		}
	}
	if root == nil {
		return usageErr(fmt.Errorf("%s is not a configured root (library.master or a profile root)", arg))
	}
	out, m, err := roots.Init(ctx, d.Q, root.Kind, target)
	if err != nil {
		return failureErr(err)
	}
	fmt.Fprintf(a.stdout, "%s: %s %s root %s\n", root.Key, out, root.Kind, m.ID)
	return nil
}

func resolveDir(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(real); err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", path)
	}
	return real, nil
}

// scanTarget is one root a scan walks.
type scanTarget struct {
	kind, name string
	root       fsafe.Root
	scope      string
}

func (a *app) doctorScan(ctx context.Context, path string) error {
	s, err := a.openConfig()
	if err != nil {
		return err
	}
	_, d, l, err := a.openDoctorWriter(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = l.Release() }()
	defer d.Close()

	targets := []scanTarget{{kind: config.MasterKind, root: s.master, scope: s.master.Path}}
	for _, name := range slices.Sorted(maps.Keys(s.cfg.Profiles)) {
		root, err := fsafe.NewRoot(s.cfg.Profiles[name].Root)
		if err != nil {
			return usageErr(err)
		}
		targets = append(targets, scanTarget{kind: config.ProfileKind(name), name: name, root: root, scope: root.Path})
	}
	if path != "" {
		scope, err := resolveDir(path)
		if err != nil {
			return usageErr(err)
		}
		var picked []scanTarget
		for _, t := range targets {
			rel, inside := t.root.Rel(scope)
			if inside && (rel == roots.StateDir || strings.HasPrefix(rel, roots.StateDir+string(filepath.Separator))) {
				return usageErr(fmt.Errorf("%s is inside %s, which scans skip", path, roots.StateDir))
			}
			if inside || scope == t.root.Path {
				t.scope = scope
				picked = append(picked, t)
			}
		}
		if len(picked) == 0 {
			return usageErr(fmt.Errorf("%s is outside the master and profile roots", path))
		}
		targets = picked
	}

	known, err := d.Q.ListRoots(ctx)
	if err != nil {
		return failureErr(err)
	}
	results := map[string]*doctor.ScanResult{}
	total := 0
	counts := map[string]int{}
	complete := true
	for _, t := range targets {
		if err := roots.Check(ctx, d.Q, t.kind, t.root.Path); err != nil {
			if t.kind == config.MasterKind || path != "" {
				return failureErr(fmt.Errorf("not scanning: %w", err))
			}
			a.warn("not scanning profile %s: %v", t.name, err)
			// A profile the catalog knows was left out, so the scan is
			// incomplete; one never initialized holds no outputs.
			if slices.ContainsFunc(known, func(r dbq.Root) bool { return r.Kind == t.kind }) {
				complete = false
			}
			continue
		}
		var res *doctor.ScanResult
		if t.kind == config.MasterKind {
			res, err = doctor.Scan(ctx, d, t.root, t.scope)
		} else {
			res, err = doctor.ScanProfile(ctx, d, t.name, t.root, t.scope)
		}
		if err != nil {
			return failureErr(err)
		}
		results[t.kind] = res
		for _, e := range res.Errs {
			a.warn("%v", e)
		}
		prefix := ""
		if t.kind != config.MasterKind {
			prefix = t.name + ": "
		}
		for _, f := range res.Findings {
			counts[f.Kind]++
			fmt.Fprintf(a.stdout, "%s: %s%s%s\n", f.Kind, prefix, f.Path, suffix(f.Detail))
		}
		total += res.Files
		complete = complete && res.Complete
	}
	if err := doctor.Record(ctx, d, results, complete); err != nil {
		return failureErr(err)
	}
	state := "complete"
	if !complete {
		state = "incomplete; nothing recorded as missing"
	}
	fmt.Fprintf(a.stdout, "scanned %d catalogued file(s) (%s): %d uncatalogued, %d missing, %d changed\n",
		total, state, counts["uncatalogued"], counts["missing"], counts["changed"])
	if !complete {
		return failureErr(errPartial)
	}
	return nil
}
