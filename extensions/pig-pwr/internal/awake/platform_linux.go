//go:build linux

package awake

import (
	"os/exec"
)

// platformImpl keeps the system awake with systemd-inhibit, which takes a
// logind inhibitor of type sleep:idle and holds it while its child runs. The
// child is a shell watching the extension's pid, so the inhibitor dies with
// pig-pwr even when the extension is SIGKILLed.
//
// logind has no display inhibitor, so display keep-alive stays unsupported
// here: a display request is dropped with one warning rather than failing.
var platformImpl = Platform{
	Name:    "systemd-inhibit (Linux)",
	Display: false,
	Probe: func() error {
		if _, err := exec.LookPath("systemd-inhibit"); err != nil {
			return err
		}
		return nil
	},
	Acquire: func(display bool) (func() error, error) {
		cmd := exec.Command("systemd-inhibit",
			"--what", "sleep:idle",
			"--who", "pig-pwr",
			"--why", "Pig agent run is active",
			"--mode", "block",
			"sh", "-c", parentWatchScript())
		return startGroup(cmd, startGrace)
	},
}
