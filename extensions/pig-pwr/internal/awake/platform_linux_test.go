//go:build linux

package awake

import "testing"

// TestRealLinuxBackend starts and kills a real systemd-inhibit hold. It skips
// where logind is not running (containers, WSL): that is an environment
// limitation the extension also fails soft on, not a broken backend.
func TestRealLinuxBackend(t *testing.T) {
	if err := platformImpl.Probe(); err != nil {
		t.Skipf("systemd-inhibit unavailable: %v", err)
	}
	if platformImpl.Display {
		t.Fatal("logind has no display inhibitor; the backend must not claim one")
	}

	release, err := platformImpl.Acquire(false)
	if err != nil {
		t.Skipf("logind unavailable: %v", err)
	}
	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}
}
