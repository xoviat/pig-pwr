// Package pig_pwr keeps the machine awake while a Pig run is active, so an
// automatic idle suspend cannot interrupt a turn that is still working.
//
// The lifecycle contract:
//
//	session_start     arm the mechanism and warn once when this OS has no backend
//	agent_start       SetThreadExecutionState / caffeinate / systemd-inhibit on
//	agent_settled     release (runs settle on abort and error too)
//	session_shutdown  clear and join the owner goroutine
//
// Handlers only record intent and return; the platform work happens on one
// long-lived goroutine owned by the engine, and every failure is logged and
// swallowed so pig-pwr can never break the run it watches.
package pig_pwr

import (
	"fmt"
	"os"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"example.com/pig-pwr/internal/awake"
)

// statusKey is the footer status line shown while the system is held awake.
const statusKey = "pig-pwr"

// statusIcon is the whole status line while the system is held awake: one
// glyph keeps the footer short, and the /pig-pwr command still spells out the
// backend and settings in words.
const statusIcon = "⚡"

// Extension builds the pig-pwr factory.
func Extension() *sdk.Extension {
	ext := sdk.New("pig-pwr")

	engine := awake.New(func(message string) {
		fmt.Fprintln(os.Stderr, "pig-pwr:", message)
	})

	ext.OnSessionStart(func(ctx sdk.Context, _ map[string]any) (any, error) {
		settings := readSettings(ctx)
		if !settings.Enabled {
			return nil, nil
		}
		if err := engine.Start(); err != nil {
			// Fail soft: warn once, stay a no-op, keep the run healthy.
			ctx.Notify("pig-pwr: "+err.Error()+" — staying idle-safe (no keep-awake here)", "warn")
			return nil, nil
		}
		fmt.Fprintln(os.Stderr, "pig-pwr: armed with", engine.Platform())
		return nil, nil
	})

	ext.OnEvent(sdk.EventAgentStart, func(ctx sdk.Context, _ map[string]any) (any, error) {
		settings := readSettings(ctx)
		if !settings.Enabled {
			return nil, nil
		}
		if err := engine.Acquire(settings.Display); err != nil {
			// Unsupported OS already warned at session_start; the engine logs
			// anything else. Either way, never fail the emission.
			return nil, nil
		}
		ctx.SetStatus(statusKey, statusIcon)
		return nil, nil
	})

	ext.OnEvent(sdk.EventAgentSettled, func(ctx sdk.Context, _ map[string]any) (any, error) {
		engine.Release()
		ctx.ClearStatus(statusKey)
		return nil, nil
	})

	ext.OnSessionShutdown(func(ctx sdk.Context, _ map[string]any) (any, error) {
		// Clears the state and joins the owner goroutine; the process is
		// exiting either way, and a stuck flag would keep the machine up
		// forever after Pig is gone.
		engine.Stop()
		ctx.ClearStatus(statusKey)
		return nil, nil
	})

	ext.Command("pig-pwr", "Show whether pig-pwr is holding the system awake.", func(ctx sdk.Context, _ string) error {
		settings := readSettings(ctx)
		state := "idle"
		if engine.Held() {
			state = "holding"
		}
		line := fmt.Sprintf("pig-pwr: backend=%s held=%s enabled=%v display=%v",
			engine.Platform(), state, settings.Enabled, settings.Display)
		if err := engine.Err(); err != nil {
			line += " (" + err.Error() + ")"
		}
		ctx.Notify(line, "info")
		return nil
	})

	return ext
}

// readSettings reads the pig-pwr keys from the host's effective settings. A
// host that has sent no settings yet gets the defaults: on, no display.
func readSettings(ctx sdk.Context) awake.Settings {
	settings, err := ctx.GetSettings()
	if err != nil {
		return awake.DefaultSettings()
	}
	return awake.ParseSettings(settings)
}
