//go:build darwin

package awake

import (
	"os/exec"
)

// platformImpl keeps the system awake with caffeinate, macOS's own tool: -i
// blocks idle system sleep, -d also keeps the display on. caffeinate holds the
// assertion only while its utility runs, so pig-pwr runs a shell that watches
// the extension's pid; killing the group (release) or losing the extension
// (the pid watch) both end the assertion.
var platformImpl = Platform{
	Name:    "caffeinate (macOS)",
	Display: true,
	Probe: func() error {
		if _, err := exec.LookPath("caffeinate"); err != nil {
			return err
		}
		return nil
	},
	Acquire: func(display bool) (func() error, error) {
		args := []string{"-i"}
		if display {
			args = append(args, "-d")
		}
		args = append(args, "sh", "-c", parentWatchScript())
		return startGroup(exec.Command("caffeinate", args...), startGrace)
	},
}
