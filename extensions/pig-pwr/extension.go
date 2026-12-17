// Package pig_pwr keeps the machine awake while a Pig run is active — an
// agent turn, or a background task pig-bg-tasks is still running — so an
// automatic idle suspend cannot interrupt work that is still going.
//
// The lifecycle contract:
//
//	session_start     arm the mechanism, warn once when this OS has no
//	                  backend, and try to subscribe to pig-bg-tasks'
//	                  task-busy notifications for this session
//	agent_start       add the run as a hold reason
//	agent_settled     drop it (runs settle on abort and error too)
//	task-busy true    add pig-bg-tasks' busy state as a hold reason
//	task-busy false   drop it; a vanished link drops it too
//	session_shutdown  stop the subscription, clear every reason, join the
//	                  owner goroutine
//
// The last reason down releases after a 30-second grace
// (awake.releaseGrace): a task's completion drops the task reason and
// queues the resume that re-takes the run reason milliseconds later, and
// releasing instantly can let the OS commit to an idle sleep inside that
// gap — suspending the resume's in-flight request. A reason that comes
// back inside the window cancels the release; session_shutdown still
// releases immediately.
//
// Handlers only record intent and return; the platform work happens on one
// long-lived goroutine owned by the engine, and every failure is logged and
// swallowed so pig-pwr can never break the run it watches. The two hold
// reasons are combined before they reach the engine, so releasing one never
// releases the other.
package pig_pwr

import (
	"sync/atomic"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"example.com/pig-pwr/internal/awake"
	"example.com/pig-pwr/internal/diag"
)

// statusKey is the footer status line shown while the system is held awake.
const statusKey = "pig-pwr"

// statusIcon is the whole status line while the system is held awake: one
// glyph keeps the footer short.
const statusIcon = "⚡"

// Extension builds the pig-pwr factory.
func Extension() *sdk.Extension {
	ext := sdk.New("pig-pwr")

	engine := awake.New(func(message string) {
		diag.Logf("%s", message)
	})

	// The combined hold lives outside the handlers: it is written by the
	// agent events and by the pig-bg-tasks subscription's reader goroutine
	// alike, and it owns the status line both report through.
	var reasons atomic.Pointer[awake.Reasons]
	var watcher atomic.Pointer[taskWatch]

	ext.OnSessionStart(func(ctx sdk.Context, _ map[string]any) (any, error) {
		reasons.Store(awake.NewReasons(engine, func(held bool) {
			if held {
				ctx.SetStatus(statusKey, statusIcon)
			} else {
				ctx.ClearStatus(statusKey)
			}
		}))
		settings := readSettings(ctx)
		if !settings.Enabled {
			return nil, nil
		}
		if err := engine.Start(); err != nil {
			// Fail soft: warn once, stay a no-op, keep the run healthy.
			ctx.Notify("pig-pwr: "+err.Error()+" — staying idle-safe (no keep-awake here)", "warn")
			return nil, nil
		}
		diag.Logf("armed with %s", engine.Platform())
		// The pig-bg-tasks busy-watch. Detecting the plugin is the
		// subscription itself: no link socket (not installed) or a refused
		// op (too old for watch-tasks) leaves this watch inactive and the
		// agent-run reason alone. Nothing else inspects installs or versions.
		if sessionID, err := ctx.GetSessionID(); err == nil && sessionID != "" {
			watcher.Store(startTaskWatch(ctx, sessionID, reasons.Load()))
		}
		return nil, nil
	})

	ext.OnEvent(sdk.EventAgentStart, func(ctx sdk.Context, _ map[string]any) (any, error) {
		settings := readSettings(ctx)
		if !settings.Enabled {
			return nil, nil
		}
		if r := reasons.Load(); r != nil {
			// Unsupported OS already warned at session_start; the engine
			// logs anything else. Either way, never fail the emission.
			r.Set(awake.ReasonRun, true, settings.Display)
		}
		return nil, nil
	})

	ext.OnEvent(sdk.EventAgentSettled, func(ctx sdk.Context, _ map[string]any) (any, error) {
		if r := reasons.Load(); r != nil {
			r.Set(awake.ReasonRun, false, false)
		}
		return nil, nil
	})

	ext.OnSessionShutdown(func(ctx sdk.Context, _ map[string]any) (any, error) {
		// Stop the subscription first: while it is running it may still
		// record a busy state, and a reason recorded after Clear would keep
		// the machine up with nobody left to release it.
		if w := watcher.Swap(nil); w != nil {
			w.Stop()
		}
		// Clears every reason and joins the owner goroutine; the process is
		// exiting either way, and a stuck flag would keep the machine up
		// forever after Pig is gone.
		if r := reasons.Swap(nil); r != nil {
			r.Clear()
		}
		engine.Stop()
		ctx.ClearStatus(statusKey)
		return nil, nil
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
