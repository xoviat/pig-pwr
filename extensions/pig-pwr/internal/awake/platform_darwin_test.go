//go:build darwin

package awake

import "testing"

// TestRealDarwinBackend starts and kills a real caffeinate hold.
func TestRealDarwinBackend(t *testing.T) {
	if err := platformImpl.Probe(); err != nil {
		t.Skipf("caffeinate unavailable: %v", err)
	}
	if !platformImpl.Display {
		t.Fatal("darwin backend must report display support")
	}

	release, err := platformImpl.Acquire(false)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if err := release(); err != nil {
		t.Fatalf("release: %v", err)
	}
}
