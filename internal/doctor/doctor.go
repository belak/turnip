// Package doctor checks Turnip's environment: helpers, roots, and the
// database. Every check is read-only.
package doctor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver" // registers the sqlite3 driver

	"github.com/belak/turnip/internal/config"
	"github.com/belak/turnip/internal/db"
	"github.com/belak/turnip/internal/db/dbq"
	"github.com/belak/turnip/internal/lock"
	"github.com/belak/turnip/internal/roots"
)

// Helpers are the executables Turnip runs, in check order.
var Helpers = []string{"flac", "lame", "rsgain"}

// helperTimeout bounds each helper's --version run.
const helperTimeout = 10 * time.Second

var (
	ansi        = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	versionLike = regexp.MustCompile(`\d+(\.\d+)+`)
)

// Status is a check outcome.
type Status uint8

// Check outcomes.
const (
	OK Status = iota
	Info
	Fail
)

func (s Status) String() string {
	switch s {
	case OK:
		return "ok"
	case Info:
		return "info"
	default:
		return "FAIL"
	}
}

// Check is one line of the doctor report.
type Check struct {
	Kind   string
	Name   string
	Status Status
	Detail string
}

// Helper finds a helper on PATH and reads its version.
func Helper(ctx context.Context, name string) Check {
	c := Check{Kind: "helper", Name: name}
	path, err := exec.LookPath(name)
	if err != nil {
		c.Status = Fail
		c.Detail = "not found on PATH"
		return c
	}

	ctx, cancel := context.WithTimeout(ctx, helperTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	if err != nil {
		c.Status = Fail
		c.Detail = fmt.Sprintf("%s --version: %v", path, err)
		return c
	}

	version := versionLike.FindString(ansi.ReplaceAllString(string(out), ""))
	if version == "" {
		version = "unknown version"
	}
	c.Detail = fmt.Sprintf("%s %s", version, path)
	return c
}

// Roots checks that each root is absolute, exists, is a directory, and
// does not overlap another, and notes whether it is a mount point, which
// is informational only.
func Roots(roots []config.Root) []Check {
	failed := map[string][]error{}
	for _, err := range config.CheckRoots(roots) {
		failed[err.Key] = append(failed[err.Key], err.Err)
	}

	var checks []Check
	for _, r := range roots {
		c := Check{Kind: "root", Name: r.Key}
		if errs := failed[r.Key]; len(errs) > 0 {
			c.Status = Fail
			c.Detail = errors.Join(errs...).Error()
			checks = append(checks, c)
			continue
		}
		mount, err := isMountPoint(r.Path)
		switch {
		case err != nil:
			c.Detail = fmt.Sprintf("%s (mount point unknown: %v)", r.Path, err)
		case mount:
			c.Detail = r.Path + " (mount point)"
		default:
			c.Detail = r.Path + " (not a mount point)"
		}
		checks = append(checks, c)
	}
	return checks
}

// isMountPoint reports whether dir is on a different device from its
// parent.
func isMountPoint(dir string) (bool, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return false, err
	}
	parent, err := os.Stat(filepath.Dir(dir))
	if err != nil {
		return false, err
	}
	a, ok1 := info.Sys().(*syscall.Stat_t)
	b, ok2 := parent.Sys().(*syscall.Stat_t)
	if !ok1 || !ok2 {
		return false, errors.New("no device information")
	}
	return a.Dev != b.Dev, nil
}

// Database checks the catalog file's integrity, opened read-only. A
// missing database is not a failure; nothing has created it yet.
func Database(ctx context.Context, path string) Check {
	c := Check{Kind: "database", Name: path}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		c.Status = Info
		c.Detail = "not created yet"
		return c
	} else if err != nil {
		c.Status = Fail
		c.Detail = err.Error()
		return c
	}

	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}).String()
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		c.Status = Fail
		c.Detail = err.Error()
		return c
	}
	defer db.Close()

	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&result); err != nil {
		c.Status = Fail
		c.Detail = fmt.Sprintf("integrity check: %v", err)
		return c
	}
	if result != "ok" {
		c.Status = Fail
		c.Detail = "integrity check: " + result
		return c
	}
	c.Detail = "integrity ok"
	return c
}

// Marker checks a root's marker against the catalog's roots. known is nil
// when there is no catalog yet.
func Marker(r config.Root, known []dbq.Root) Check {
	c := Check{Kind: "marker", Name: r.Key}
	m, err := roots.ReadMarker(r.Path)
	var want *dbq.Root
	for i := range known {
		if known[i].Kind == r.Kind {
			want = &known[i]
		}
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		c.Detail = fmt.Sprintf("no marker; run: turnip doctor --init-root %q", r.Path)
		c.Status = Fail
		if r.Kind != config.MasterKind {
			c.Status = Info
			c.Detail += " (needed by export)"
		}
	case err != nil:
		c.Status, c.Detail = Fail, err.Error()
	case m.Kind != r.Kind:
		c.Status, c.Detail = Fail, fmt.Sprintf("marked as a %s root", m.Kind)
	case want == nil:
		c.Status = Fail
		c.Detail = fmt.Sprintf("root %s is not in the catalog; run: turnip doctor --init-root %q", m.ID, r.Path)
	case want.ID != m.ID:
		c.Status = Fail
		c.Detail = fmt.Sprintf("root %s, but the catalog expects %s (last at %s)", m.ID, want.ID, want.Path)
	default:
		c.Detail = "root " + m.ID
	}
	return c
}

// Lock reports who holds the writer lock.
func Lock(path string) Check {
	c := Check{Kind: "lock", Name: path}
	pid, err := lock.Holder(path)
	switch {
	case err != nil:
		c.Status, c.Detail = Fail, err.Error()
	case pid != 0:
		c.Status, c.Detail = Info, fmt.Sprintf("held by pid %d", pid)
	default:
		c.Detail = "free"
	}
	return c
}

// Schema reports pending migrations of an existing database.
func Schema(ctx context.Context, path string) Check {
	c := Check{Kind: "schema", Name: path}
	if _, err := os.Stat(path); err != nil {
		c.Status, c.Detail = Info, "no database"
		return c
	}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}).String()
	sqlDB, err := sql.Open("sqlite3", dsn)
	if err != nil {
		c.Status, c.Detail = Fail, err.Error()
		return c
	}
	defer sqlDB.Close()
	pending, err := db.Pending(ctx, sqlDB)
	switch {
	case err != nil:
		c.Status, c.Detail = Info, "migrations not readable: "+err.Error()
	case len(pending) > 0:
		c.Status, c.Detail = Info, fmt.Sprintf("%d migration(s) pending; the next writer applies them", len(pending))
	default:
		c.Detail = "up to date"
	}
	return c
}

// NFS reports the attribute-cache mount options of an NFS root, which
// decide how quickly outside changes show up in stat. Linux only.
func NFS(r config.Root) (Check, bool) {
	data, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return Check{}, false
	}
	real, err := filepath.EvalSymlinks(r.Path)
	if err != nil {
		return Check{}, false
	}
	best, fstype, opts := "", "", ""
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		mnt := strings.ReplaceAll(f[1], `\040`, " ")
		if (real == mnt || strings.HasPrefix(real, strings.TrimSuffix(mnt, "/")+"/")) && len(mnt) > len(best) {
			best, fstype, opts = mnt, f[2], f[3]
		}
	}
	if !strings.HasPrefix(fstype, "nfs") {
		return Check{}, false
	}
	var ac []string
	for _, o := range strings.Split(opts, ",") {
		if strings.HasPrefix(o, "ac") || o == "noac" || strings.HasPrefix(o, "lookupcache") {
			ac = append(ac, o)
		}
	}
	detail := fmt.Sprintf("%s on %s; attribute cache: default (changes can take up to 60s to show)", fstype, best)
	if len(ac) > 0 {
		detail = fmt.Sprintf("%s on %s; attribute cache: %s", fstype, best, strings.Join(ac, ","))
	}
	return Check{Kind: "nfs", Name: r.Key, Status: Info, Detail: detail}, true
}
