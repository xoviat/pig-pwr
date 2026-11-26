package awake

import "sync"

// Reason is one independent cause to keep the machine awake. The engine
// has a single hold, so independent causes must be combined before they
// reach it: releasing one of them must not release the other's.
type Reason int

const (
	// ReasonRun is an active agent run: agent_start → agent_settled.
	ReasonRun Reason = iota
	// ReasonTasks is pig-bg-tasks reporting at least one running task
	// (background or foreground), over its link's task-busy subscription.
	ReasonTasks
)

// Reasons combines the independent hold reasons into the engine's one
// hold. Set is the only thing that touches the engine after
// session_start, so the platform state and the status line reported
// through onChange always describe the same combination: held while ANY
// reason is up, released only when NONE is.
type Reasons struct {
	mu       sync.Mutex
	engine   *Engine
	onChange func(held bool)

	run          bool
	tasks        bool
	runDisplay   bool
	tasksDisplay bool

	held    bool
	display bool // display flag the hold was taken with (valid when held)
}

// NewReasons returns a combiner over engine. onChange is called (outside
// the lock) exactly when the combined hold changes, with the new state;
// nil discards it.
func NewReasons(engine *Engine, onChange func(held bool)) *Reasons {
	if onChange == nil {
		onChange = func(bool) {}
	}
	return &Reasons{engine: engine, onChange: onChange}
}

// Set turns one reason on or off. display is the effective
// `pig-pwr.display` setting for that reason: it applies while that reason
// holds, so a reason that asks for the display re-arms the hold with it
// and a reason that stops contributing lets the remaining ones decide.
func (r *Reasons) Set(reason Reason, on bool, display bool) {
	r.mu.Lock()
	switch reason {
	case ReasonRun:
		r.run, r.runDisplay = on, display
	case ReasonTasks:
		r.tasks, r.tasksDisplay = on, display
	}
	report := r.apply()
	r.mu.Unlock()
	if report != nil {
		report()
	}
}

// Clear drops every reason at once — the session is ending, so nothing may
// keep the machine up afterwards.
func (r *Reasons) Clear() {
	r.mu.Lock()
	r.run, r.tasks = false, false
	r.runDisplay, r.tasksDisplay = false, false
	report := r.apply()
	r.mu.Unlock()
	if report != nil {
		report()
	}
}

// Held reports the combined state: true while any reason is up.
func (r *Reasons) Held() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.held
}

// apply moves the engine to the combined state and returns the status
// report to run after the lock is released (nil when nothing changed).
// Callers hold r.mu. The engine call runs under the lock: it only
// records the wanted state and wakes the keeper, so no platform work
// happens here.
func (r *Reasons) apply() func() {
	desired := r.run || r.tasks
	wantDisplay := (r.run && r.runDisplay) || (r.tasks && r.tasksDisplay)
	if desired == r.held && (!desired || wantDisplay == r.display) {
		return nil // nothing to do: same hold, same flags
	}
	if desired {
		if err := r.engine.Acquire(wantDisplay); err != nil {
			return nil // no backend / already stopped: stay as we were
		}
		r.display = wantDisplay
	} else {
		r.engine.Release()
		r.display = false
	}
	changed := r.held != desired
	r.held = desired
	if !changed {
		return nil
	}
	onChange, held := r.onChange, r.held
	return func() { onChange(held) }
}
