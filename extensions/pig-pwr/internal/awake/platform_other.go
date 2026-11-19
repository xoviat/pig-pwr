//go:build !windows && !darwin && !linux

package awake

import (
	"fmt"
	"runtime"
)

// platformImpl is the fail-soft backend for operating systems without one.
// The probe fails, so the engine logs a single warning at session start and
// every handler becomes a no-op; pig-pwr never breaks the run it watches.
var platformImpl = Platform{
	Name:    "no backend (" + runtime.GOOS + ")",
	Display: false,
	Probe: func() error {
		return fmt.Errorf("no keep-awake backend for %s/%s", runtime.GOOS, runtime.GOARCH)
	},
	Acquire: func(display bool) (func() error, error) {
		return nil, fmt.Errorf("no keep-awake backend for %s/%s", runtime.GOOS, runtime.GOARCH)
	},
}
