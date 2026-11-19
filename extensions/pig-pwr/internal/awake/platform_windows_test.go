//go:build windows

package awake

import (
	"runtime"
	"testing"
)

// TestRealWindowsBackend drives the real kernel32 call. The test locks its OS
// thread the way the keeper does, because the execution state belongs to the
// calling thread: releasing from a different thread would not undo the set.
func TestRealWindowsBackend(t *testing.T) {
	if err := platformImpl.Probe(); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !platformImpl.Display {
		t.Fatal("windows backend must report display support")
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	release, err := platformImpl.Acquire(false)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}

	release, err = platformImpl.Acquire(true)
	if err != nil {
		t.Fatalf("acquire with display: %v", err)
	}
	if err := release(); err != nil {
		t.Fatalf("release with display: %v", err)
	}
}
