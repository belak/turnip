// Package helper finds the external programs Turnip runs and reads their
// versions.
package helper

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"time"
)

// timeout bounds each --version run.
const timeout = 10 * time.Second

var (
	ansi        = regexp.MustCompile(`\x1b\[[0-9;]*m`)
	versionLike = regexp.MustCompile(`\d+(\.\d+)+`)
)

// Version finds name on PATH and returns its path and the first dotted
// version number in its --version output, or "unknown version".
func Version(ctx context.Context, name string) (path, version string, err error) {
	path, err = exec.LookPath(name)
	if err != nil {
		return "", "", fmt.Errorf("%s is not on PATH", name)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	if err != nil {
		return path, "", fmt.Errorf("%s --version: %w", path, err)
	}
	version = versionLike.FindString(ansi.ReplaceAllString(string(out), ""))
	if version == "" {
		version = "unknown version"
	}
	return path, version, nil
}

// Versions caches helper versions for one command. A helper that is
// missing or fails has an empty version and its error.
type Versions struct {
	ctx  context.Context
	seen map[string]result
}

type result struct {
	version string
	err     error
}

// NewVersions returns an empty cache that looks helpers up with ctx.
func NewVersions(ctx context.Context) *Versions {
	return &Versions{ctx: ctx, seen: map[string]result{}}
}

// Get returns a helper's version, or "" and why it is unavailable.
func (v *Versions) Get(name string) (string, error) {
	r, ok := v.seen[name]
	if !ok {
		_, r.version, r.err = Version(v.ctx, name)
		v.seen[name] = r
	}
	return r.version, r.err
}
