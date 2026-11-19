// Package awake keeps the machine awake while a Pig run is active.
//
// The extension owns one long-lived goroutine, the keeper, and the keeper is
// the only caller of the platform backend. On Windows SetThreadExecutionState
// belongs to the calling thread, so the keeper locks its OS thread for its
// whole life and applies every set and clear from that thread. On macOS and
// Linux the backend holds a child process (caffeinate, systemd-inhibit) that
// also dies with the extension: the child watches our pid and exits when it is
// gone, so a crashed or killed extension never leaves a machine that cannot
// sleep.
//
// Every backend fails soft. A missing tool, an unsupported OS, or a zero
// return logs one warning and the mechanism becomes a no-op; pig-pwr never
// breaks the run it watches.
package awake

// Settings are the pig-pwr keys read out of the host's effective settings
// object.
type Settings struct {
	// Enabled is the master switch. False makes every handler a no-op.
	Enabled bool
	// Display also keeps the display on where the backend supports it.
	Display bool
}

// SettingsKey is the top-level key pig-pwr reads in the settings object:
//
//	{ "pig-pwr": { "enabled": true, "display": false } }
const SettingsKey = "pig-pwr"

// DefaultSettings returns the defaults: on, without display keep-alive.
func DefaultSettings() Settings {
	return Settings{Enabled: true}
}

// ParseSettings reads SettingsKey out of the effective settings. A missing,
// wrongly typed, or malformed value keeps the default, so a bad setting never
// breaks a session.
func ParseSettings(settings map[string]any) Settings {
	s := DefaultSettings()
	raw, ok := settings[SettingsKey]
	if !ok {
		return s
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return s
	}
	if enabled, ok := object["enabled"].(bool); ok {
		s.Enabled = enabled
	}
	if display, ok := object["display"].(bool); ok {
		s.Display = display
	}
	return s
}

// Platform is one OS keep-awake backend.
type Platform struct {
	// Name identifies the backend in status output and warnings.
	Name string
	// Display reports whether the backend can also keep the display on.
	Display bool
	// Probe reports whether the backend can work here. It changes no state.
	Probe func() error
	// Acquire turns the mechanism on. It runs only on the keeper goroutine and
	// returns a function that turns it off again.
	Acquire func(display bool) (release func() error, err error)
}
