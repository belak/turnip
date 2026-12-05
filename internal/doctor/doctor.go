// Package doctor checks Turnip's environment: the helpers it runs and the
// marked roots. Every check is read-only.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/belak/turnip/internal/helper"
	"github.com/belak/turnip/internal/marker"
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

// Helper finds a helper, a name on PATH or a path, and reads its version.
func Helper(ctx context.Context, name, bin string) Check {
	c := Check{Kind: "helper", Name: name}
	path, version, err := helper.Version(ctx, bin)
	switch {
	case path == "":
		c.Status = Fail
		c.Detail = bin + " not found"
	case err != nil:
		c.Status = Fail
		c.Detail = err.Error()
	default:
		c.Detail = fmt.Sprintf("%s %s", version, path)
	}
	return c
}

// Root checks that a root holds its marker file with the content want.
// fix is the command that writes it. A missing root is only Info when
// missing is: a player that is not plugged in.
func Root(kind, root, file, want, fix string, missing Status) Check {
	c := Check{Kind: kind, Name: root}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		c.Status, c.Detail = missing, "not a directory; not mounted?"
		return c
	}
	err := marker.Check(root, file, want)
	switch {
	case errors.Is(err, marker.ErrMissing):
		c.Status, c.Detail = Fail, "no "+file+"; "+fix+" marks it"
	case err != nil:
		c.Status, c.Detail = Fail, err.Error()
	default:
		c.Detail = "marked"
	}
	return c
}
