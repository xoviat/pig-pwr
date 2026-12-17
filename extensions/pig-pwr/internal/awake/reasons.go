package awake

import (
	"sync"
	"time"
)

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

// releaseGrace is how long the hold survives after the last reason drops.
// A background task's completion does two things milliseconds apart: it
// drops the task reason, and it queues the resume turn that re-takes the
// run reason. Releasing the instant the count hits zero raced that resume:
// Windows, whose idle timer had already expired during the hold, began an
// idle sleep inside the gap — on 2026-12-17 the sleep transition started
// 73 ms before the completion notification even landed, and the resume's
// in-flight request was suspended with it (the session woke to "Request
// timed out."). The grace gives the resume time to re-take the hold, and a
// reason that comes back inside the window cancels the release outright.
const releaseGrace = 30 * time.Second

// Reasons combines the independent hold reasons into the engine's one
// hold. Set and the grace window it arms are the only things that touch
// the engine after session_start, so the platform state and the status
// line reported through onChange always describe the same combination:
// held while ANY reason is up, released (after the grace) only when NONE
// is.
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

	// releaseDelay is the grace between the last reason down and the
	// engine release: releaseGrace in production, zeroed by the tests
	// that exercise the original contract.
	releaseDelay time.Duration
	// releaseTimer is the armed grace window, nil while no window is
	// pending. generation stamps each window so a callback already in
	// flight when its window was cancelled cannot release a newer one.
	releaseTimer *time.Timer
	generation   uint64
}

// NewReasons returns a combiner over engine. onChange is called (outside
// the lock) exactly when the combined hold changes, with the new state;
// nil discards it.
func NewReasons(engine *Engine, onChange func(held bool)) *Reasons {
	if onChange == nil {
		onChange = func(bool) {}
	}
	return &Reasons{engine: engine, onChange: onChange, releaseDelay: releaseGrace}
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
// keep the machine up afterwards. It releases immediately: the grace
// exists to give a resume time to re-take the hold, and a session that is
// shutting down has no resume left to protect.
func (r *Reasons) Clear() {
	r.mu.Lock()
	r.run, r.tasks = false, false
	r.runDisplay, r.tasksDisplay = false, false
	report := r.releaseLocked()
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
//
// The last reason down arms the releaseGrace window instead of releasing:
// the hold — and the status line — stays up until the window elapses
// untouched, and a reason that comes back inside it cancels the release.
func (r *Reasons) apply() func() {
	desired := r.run || r.tasks
	wantDisplay := (r.run && r.runDisplay) || (r.tasks && r.tasksDisplay)
	if desired {
		r.cancelRelease()
		if r.held && wantDisplay == r.display {
			return nil // nothing to do: same hold, same flags
		}
		if err := r.engine.Acquire(wantDisplay); err != nil {
			return nil // no backend / already stopped: stay as we were
		}
		r.display = wantDisplay
		if r.held {
			return nil // flags re-armed; the hold itself did not change
		}
		r.held = true
		onChange := r.onChange
		return func() { onChange(true) }
	}
	// Nothing is up: release now when the grace is off (or nothing was
	// held to begin with), otherwise arm the window and stay held.
	if !r.held || r.releaseTimer != nil {
		return nil
	}
	if r.releaseDelay <= 0 {
		return r.releaseLocked()
	}
	r.generation++
	generation := r.generation
	r.releaseTimer = time.AfterFunc(r.releaseDelay, func() { r.expire(generation) })
	return nil // still held: no status change until the window elapses
}

// cancelRelease disarms a pending grace window. Callers hold r.mu.
func (r *Reasons) cancelRelease() {
	if r.releaseTimer != nil {
		r.releaseTimer.Stop()
		r.releaseTimer = nil
	}
}

// releaseLocked drops the engine hold immediately — no grace — and returns
// the status report to run after the lock is released (nil when nothing
// was held). Callers hold r.mu.
func (r *Reasons) releaseLocked() func() {
	r.cancelRelease()
	if !r.held {
		return nil
	}
	r.engine.Release()
	r.display = false
	r.held = false
	onChange := r.onChange
	return func() { onChange(false) }
}

// expire is a grace window firing. It re-checks under the lock: a reason
// that came back has already cancelled this window (or is one lock away
// from re-taking the hold), and a stale callback whose window was replaced
// must not release the newer one early.
func (r *Reasons) expire(generation uint64) {
	r.mu.Lock()
	if r.run || r.tasks || r.generation != generation {
		r.mu.Unlock()
		return
	}
	report := r.releaseLocked()
	r.mu.Unlock()
	if report != nil {
		report()
	}
}
