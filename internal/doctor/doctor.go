// Package doctor checks Turnip's environment: the helpers it runs. Every
// check is read-only.
package doctor

import (
	"context"
	"fmt"

	"github.com/belak/turnip/internal/helper"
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
