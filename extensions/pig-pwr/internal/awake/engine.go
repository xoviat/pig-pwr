package awake

import (
	"errors"
	"fmt"
	"sync"
)

// errStopped is returned by calls made after Stop: a session that has shut
// down never re-arms the mechanism.
var errStopped = errors.New("pig-pwr already stopped")

// Engine arms the platform backend for one extension process.
type Engine struct {
	platform Platform
	logf     func(string)

	mu            sync.Mutex
	err           error // probe failure; non-nil means no backend here
	stopped       bool
	displayWarned bool
	k             *keeper
}

// New probes the platform backend this build was compiled with. logf receives
// one-line diagnostics; nil discards them.
func New(logf func(string)) *Engine {
	return newEngine(logf, platformImpl)
}

func newEngine(logf func(string), platform Platform) *Engine {
	if logf == nil {
		logf = func(string) {}
	}
	e := &Engine{platform: platform, logf: logf}
	if platform.Probe != nil {
		if err := platform.Probe(); err != nil {
			e.err = fmt.Errorf("%s: %w", platform.Name, err)
		}
	}
	return e
}

// Platform names the backend this build uses.
func (e *Engine) Platform() string {
	return e.platform.Name
}

// Err is nil when the mechanism can work here.
func (e *Engine) Err() error {
	return e.err
}

// start returns the keeper, arming it on first use, or the probe/stop error.
func (e *Engine) start() (*keeper, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.err != nil {
		return nil, e.err
	}
	if e.stopped {
		return nil, errStopped
	}
	if e.k == nil {
		e.k = newKeeper(e.platform, e.logf)
	}
	return e.k, nil
}

// Start arms the keeper, which is where the dedicated thread or child process
// owner comes to life. It is idempotent and returns the probe error when no
// backend exists here, in which case every later call is a no-op.
func (e *Engine) Start() error {
	_, err := e.start()
	return err
}

// Acquire turns the mechanism on. It records the request and returns; the
// keeper applies it on its own goroutine, so this never blocks the handler
// that asked for it. A display request the backend cannot honour is dropped
// with one warning rather than failing the run.
func (e *Engine) Acquire(display bool) error {
	k, err := e.start()
	if err != nil {
		return err
	}
	if display && !e.platform.Display {
		e.warnDisplayOnce()
		display = false
	}
	k.set(holdState{on: true, display: display})
	return nil
}

// Release turns the mechanism off. It is a no-op when nothing holds it.
func (e *Engine) Release() {
	e.mu.Lock()
	k := e.k
	e.mu.Unlock()
	if k != nil {
		k.set(holdState{})
	}
}

// Stop clears the mechanism and waits for the keeper to exit. It is
// idempotent.
func (e *Engine) Stop() {
	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return
	}
	e.stopped = true
	k := e.k
	e.mu.Unlock()
	if k != nil {
		k.Stop()
	}
}

// Held reports whether the backend is holding the system awake right now.
func (e *Engine) Held() bool {
	e.mu.Lock()
	k := e.k
	e.mu.Unlock()
	return k != nil && k.isHeld()
}

func (e *Engine) warnDisplayOnce() {
	e.mu.Lock()
	if e.displayWarned {
		e.mu.Unlock()
		return
	}
	e.displayWarned = true
	e.mu.Unlock()
	e.logf("display keep-alive is not available on " + e.platform.Name)
}
