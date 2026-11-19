package awake

import (
	"fmt"
	"runtime"
	"sync"
)

// holdState is what the keeper currently wants the platform to do.
type holdState struct {
	on      bool
	display bool
}

// keeper owns the platform hold on one goroutine. Handlers only record the
// wanted state and wake the goroutine; they never call the platform and they
// never block.
type keeper struct {
	platform Platform
	logf     func(string)

	mu       sync.Mutex
	want     holdState
	held     bool
	stopped  bool
	warned   bool
	stopOnce sync.Once

	sig  chan struct{} // capacity 1: a wake carries no payload, only a hint
	stop chan struct{}
	done chan struct{}
}

// newKeeper starts the keeper goroutine. The goroutine does no platform work
// until it is told to.
func newKeeper(platform Platform, logf func(string)) *keeper {
	k := &keeper{
		platform: platform,
		logf:     logf,
		sig:      make(chan struct{}, 1),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	go k.loop()
	return k
}

// set records the wanted state and wakes the keeper. It never blocks: only the
// latest state matters, so a pending wake is reused instead of queued.
func (k *keeper) set(want holdState) {
	k.mu.Lock()
	if k.stopped {
		k.mu.Unlock()
		return
	}
	k.want = want
	k.mu.Unlock()
	select {
	case k.sig <- struct{}{}:
	default:
	}
}

// wanted returns the latest requested state.
func (k *keeper) wanted() holdState {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.want
}

// isHeld reports whether the backend is holding the system awake right now.
func (k *keeper) isHeld() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.held
}

func (k *keeper) setHeld(held bool) {
	k.mu.Lock()
	k.held = held
	k.mu.Unlock()
}

// warnOnce logs msg the first time only, so a failing backend cannot spam the
// session log.
func (k *keeper) warnOnce(msg string) {
	k.mu.Lock()
	if k.warned {
		k.mu.Unlock()
		return
	}
	k.warned = true
	k.mu.Unlock()
	k.logf(msg)
}

func (k *keeper) logReleaseErr(err error) {
	k.logf(fmt.Sprintf("releasing keep-awake failed: %v", err))
}

// Stop clears the mechanism and waits for the keeper goroutine to exit. It is
// safe to call from any goroutine and safe to call more than once.
func (k *keeper) Stop() {
	k.stopOnce.Do(func() {
		k.mu.Lock()
		k.stopped = true
		k.mu.Unlock()
		close(k.stop)
	})
	<-k.done
}

// loop is the keeper. On Windows it runs on a locked OS thread, because the
// execution state it sets disappears when that thread exits: every acquire and
// release below therefore happens on one thread that outlives them.
func (k *keeper) loop() {
	defer close(k.done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var (
		current holdState
		release func() error
	)
	// Clear on every exit path: a stuck flag would mean a machine that never
	// sleeps after Pig exits.
	defer func() {
		if release == nil {
			return
		}
		if err := release(); err != nil {
			k.logReleaseErr(err)
		}
		k.setHeld(false)
	}()

	for {
		select {
		case <-k.sig:
			want := k.wanted()
			if want == current {
				continue
			}
			if release != nil {
				if err := release(); err != nil {
					k.logReleaseErr(err)
				}
				release = nil
				k.setHeld(false)
			}
			current = holdState{}
			if !want.on {
				continue
			}
			// Re-set unconditionally: runs serialize, and a redundant set of
			// the same flags is harmless, a missing one is not.
			hold, err := k.platform.Acquire(want.display)
			if err != nil {
				k.warnOnce(fmt.Sprintf("keep-awake unavailable (%s): %v", k.platform.Name, err))
				continue
			}
			release = hold
			current = want
			k.setHeld(true)
		case <-k.stop:
			return
		}
	}
}
