//go:build darwin || linux

package awake

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// startGrace is how long startGroup waits to see whether the child died on
// arrival: systemd-inhibit exits at once when logind is not running, and a
// caffeinate that cannot start should not be mistaken for a hold.
const startGrace = 400 * time.Millisecond

// parentWatchScript makes the hold die with the extension. The child re-checks
// our pid every few seconds and exits when it is gone, so a SIGKILLed or
// crashed extension releases the machine within seconds instead of leaving a
// caffeinate or systemd-inhibit that never ends.
func parentWatchScript() string {
	return fmt.Sprintf("while kill -0 %d 2>/dev/null; do sleep 5; done", os.Getpid())
}

// startGroup runs cmd in its own process group, fails if it exits within
// startGrace, and returns a release function that kills the whole group and
// reaps it. The release function is safe to call once.
func startGroup(cmd *exec.Cmd, grace time.Duration) (func() error, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		return nil, fmt.Errorf("%s exited immediately: %w", cmd.Path, err)
	case <-time.After(grace):
	}

	var once sync.Once
	return func() error {
		killErr := error(nil)
		once.Do(func() {
			// The group takes the child's children with it, so the pid-watch
			// shell cannot outlive the hold.
			if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
				killErr = err
			}
			// Reap, whether or not the kill succeeded; the child exits on its
			// own once the extension is gone.
			<-exited
		})
		return killErr
	}, nil
}
