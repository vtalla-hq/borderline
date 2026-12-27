//go:build !linux

package ebpf

import (
	"context"
	"errors"

	"github.com/vtalla-hq/borderline/internal/guard"
)

// Sensor needs Linux.
type Sensor struct{}

// New always fails here, after the guard check.
func New(pass guard.Pass, c Config) (*Sensor, error) {
	if err := c.check(pass); err != nil {
		return nil, err
	}
	return nil, errors.New("the eBPF sensor needs Linux")
}

// Run is never reached.
func (*Sensor) Run(context.Context) error { return errors.New("the eBPF sensor needs Linux") }
