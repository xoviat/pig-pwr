package pig_pwr

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"example.com/pig-pwr/internal/awake"
	"example.com/pig-pwr/internal/bgtasks"
)

// taskWatch is one pig-bg-tasks busy subscription. It owns the reader
// goroutine: session_start starts it, session_shutdown stops it and waits
// (briefly) for the reader to let go, so no hold for background tasks can
// outlive the session.
type taskWatch struct {
	mu     sync.Mutex
	state  string // "connecting" → "watching" → "inactive" / "ended" / "stopped"
	live   *bgtasks.Watch
	done   chan struct{}
	stopCh chan struct{}
	once   sync.Once
}

// startTaskWatch subscribes to this session's pig-bg-tasks link and holds
// the machine awake while the plugin reports busy tasks.
//
// The subscription IS the detection: a session without the plugin has no
// link socket, and a plugin too old for `op:"watch-tasks"` refuses the
// request. Either way Subscribe fails, this watch goes inactive, and only
// the agent-run reason ever holds — pig-pwr never inspects installs or
// versions to decide that.
func startTaskWatch(ctx sdk.Context, sessionID string, reasons *awake.Reasons) *taskWatch {
	w := &taskWatch{
		state:  "connecting",
		done:   make(chan struct{}),
		stopCh: make(chan struct{}),
	}
	go w.run(ctx, sessionID, reasons)
	return w
}

func (w *taskWatch) setState(state string) {
	w.mu.Lock()
	w.state = state
	w.mu.Unlock()
}

func (w *taskWatch) setLive(live *bgtasks.Watch) {
	w.mu.Lock()
	w.live = live
	w.mu.Unlock()
}

// State is the subscription's current state, for diagnostics.
func (w *taskWatch) State() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state
}

// Stop ends the subscription and waits for the reader goroutine to leave,
// bounded so a wedged host call can never hang session_shutdown. Safe to
// call more than once and from any goroutine.
func (w *taskWatch) Stop() {
	w.once.Do(func() {
		close(w.stopCh)
		w.mu.Lock()
		live := w.live
		w.mu.Unlock()
		if live != nil {
			_ = live.Close() // unblocks the reader's Next
		}
		select {
		case <-w.done:
		case <-time.After(2 * time.Second):
			fmt.Fprintln(os.Stderr, "pig-pwr: task watch did not stop within 2s; the engine stop still releases the hold")
		}
	})
}

func (w *taskWatch) run(ctx sdk.Context, sessionID string, reasons *awake.Reasons) {
	defer close(w.done)

	watch, err := bgtasks.Subscribe(bgtasks.Endpoint(sessionID), bgtasks.Options{Stop: w.stopCh})
	if err != nil {
		if errors.Is(err, bgtasks.ErrStopped) {
			w.setState("stopped")
			return
		}
		// Expected whenever pig-bg-tasks is absent or too old: one line of
		// context, and background-task holds simply stay off.
		w.setState("inactive")
		fmt.Fprintln(os.Stderr, "pig-pwr: pig-bg-tasks busy-watch inactive:", err)
		return
	}
	w.setLive(watch)
	select {
	case <-w.stopCh:
		// Stop raced the handshake; it is waiting on done right now.
		_ = watch.Close()
		w.setState("stopped")
		return
	default:
	}
	w.setState("watching")
	fmt.Fprintf(os.Stderr, "pig-pwr: busy-watch on pig-bg-tasks (busy=%v)\n", watch.Busy)

	// The ack is a snapshot: a task already running counts from now.
	setTasks(ctx, reasons, watch.Busy)
	for {
		busy, ok := watch.Next()
		if !ok {
			break
		}
		setTasks(ctx, reasons, busy)
	}
	// The link is gone (session end, plugin reload): nobody can retract a
	// busy state anymore, so stop holding on it.
	setTasks(ctx, reasons, false)
	if w.State() != "stopped" {
		w.setState("ended")
	}
	fmt.Fprintln(os.Stderr, "pig-pwr: pig-bg-tasks busy-watch ended")
}

// setTasks records one pig-bg-tasks busy state as a hold reason, reading
// the display setting fresh so a mid-session change is honoured the same
// way agent_start honours it.
func setTasks(ctx sdk.Context, reasons *awake.Reasons, busy bool) {
	if reasons == nil {
		return
	}
	reasons.Set(awake.ReasonTasks, busy, readSettings(ctx).Display)
}
