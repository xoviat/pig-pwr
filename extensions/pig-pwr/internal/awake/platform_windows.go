//go:build windows

package awake

import (
	"fmt"
	"syscall"
)

// Windows flags for SetThreadExecutionState.
const (
	// esContinuous marks the state as persistent until it is set again.
	esContinuous uintptr = 0x80000000
	// esSystemRequired blocks idle suspend (the keep-awake pig-pwr wants).
	esSystemRequired uintptr = 0x00000001
	// esDisplayRequired also keeps the display on (opt-in setting).
	esDisplayRequired uintptr = 0x00000002
)

var (
	kernel32                    = syscall.NewLazyDLL("kernel32.dll")
	procSetThreadExecutionState = kernel32.NewProc("SetThreadExecutionState")
)

// platformImpl keeps the system awake with SetThreadExecutionState. The call
// sets the state of the calling thread, so only the keeper goroutine — which
// locks its OS thread — may reach it, and clearing on the same thread undoes
// exactly what was set. The state also vanishes by itself when that thread or
// the process exits, which covers a hard kill.
var platformImpl = Platform{
	Name:    "SetThreadExecutionState (Windows)",
	Display: true,
	Probe: func() error {
		if err := procSetThreadExecutionState.Find(); err != nil {
			return fmt.Errorf("kernel32.SetThreadExecutionState not found: %w", err)
		}
		return nil
	},
	Acquire: func(display bool) (func() error, error) {
		flags := esContinuous | esSystemRequired
		if display {
			flags |= esDisplayRequired
		}
		// A zero return is a failure; GetLastError may hold the reason.
		result, _, callErr := procSetThreadExecutionState.Call(uintptr(flags))
		if result == 0 {
			return nil, fmt.Errorf("SetThreadExecutionState(%#x) returned 0: %w", flags, callErr)
		}
		return func() error {
			result, _, callErr := procSetThreadExecutionState.Call(uintptr(esContinuous))
			if result == 0 {
				return fmt.Errorf("SetThreadExecutionState(%#x) returned 0: %w", esContinuous, callErr)
			}
			return nil
		}, nil
	},
}
