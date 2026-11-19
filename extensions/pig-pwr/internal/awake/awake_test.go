package awake

import (
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fake is a platform backend that records every call it receives.
type fake struct {
	mu         sync.Mutex
	calls      []string
	probeErr   error
	acquireErr error
}

func (f *fake) platform(displaySupported bool) Platform {
	return Platform{
		Name:    "fake",
		Display: displaySupported,
		Probe:   func() error { return f.probeErr },
		Acquire: func(display bool) (func() error, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.acquireErr != nil {
				f.calls = append(f.calls, "acquire-failed")
				return nil, f.acquireErr
			}
			what := "system"
			if display {
				what = "display"
			}
			f.calls = append(f.calls, "acquire:"+what)
			return func() error {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.calls = append(f.calls, "release")
				return nil
			}, nil
		},
	}
}

func (f *fake) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// logBuffer collects engine diagnostics for assertions.
type logBuffer struct {
	mu    sync.Mutex
	lines []string
}

func (b *logBuffer) logf(message string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines, message)
}

func (b *logBuffer) all() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.lines...)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// settle drains a moment of inactivity so an unwanted extra call would show up.
func settle() { time.Sleep(50 * time.Millisecond) }

// TestStartSettleShutdownSequence is the contract: set between agent_start and
// agent_settled, clear on settle, and clear again on shutdown even if the hold
// is still up.
func TestStartSettleShutdownSequence(t *testing.T) {
	backend := &fake{}
	logs := &logBuffer{}
	engine := newEngine(logs.logf, backend.platform(true))

	if err := engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := engine.Acquire(false); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	waitFor(t, "acquire", func() bool { return engine.Held() })
	if got, want := backend.snapshot(), []string{"acquire:system"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}

	engine.Release()
	waitFor(t, "release", func() bool { return !engine.Held() })
	if got, want := backend.snapshot(), []string{"acquire:system", "release"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}

	// An aborted run settles too: acquire again, then shut down mid-hold.
	if err := engine.Acquire(true); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	waitFor(t, "re-acquire", func() bool { return engine.Held() })
	engine.Stop()

	if engine.Held() {
		t.Fatal("Held() after Stop = true, want false")
	}
	got := backend.snapshot()
	want := []string{"acquire:system", "release", "acquire:display", "release"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	if lines := logs.all(); len(lines) != 0 {
		t.Fatalf("unexpected diagnostics: %v", lines)
	}
}

// TestRepeatedAcquireIsIdempotent: a second agent_start before a settle
// re-sets the same flags, which must not release and re-acquire.
func TestRepeatedAcquireIsIdempotent(t *testing.T) {
	backend := &fake{}
	engine := newEngine(nil, backend.platform(true))

	if err := engine.Acquire(false); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	waitFor(t, "acquire", func() bool { return engine.Held() })
	if err := engine.Acquire(false); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	settle()
	if got, want := backend.snapshot(), []string{"acquire:system"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}

	// A display change while held does re-arm with the new flags.
	if err := engine.Acquire(true); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	waitFor(t, "display re-acquire", func() bool {
		calls := backend.snapshot()
		return len(calls) == 3 && calls[2] == "acquire:display"
	})
	engine.Stop()
}

// TestReleaseWithoutAcquireIsNoOp covers a settle that arrives with nothing
// held: no platform call, no error, no status to clear.
func TestReleaseWithoutAcquireIsNoOp(t *testing.T) {
	backend := &fake{}
	engine := newEngine(nil, backend.platform(true))

	engine.Release()
	settle()
	if got := backend.snapshot(); len(got) != 0 {
		t.Fatalf("calls = %v, want none", got)
	}
	engine.Stop()
	engine.Stop() // idempotent
}

// TestUnsupportedPlatformFailsSoft: the probe fails, every call returns the
// error, and the backend is never reached.
func TestUnsupportedPlatformFailsSoft(t *testing.T) {
	backend := &fake{probeErr: errors.New("no backend here")}
	engine := newEngine(nil, backend.platform(true))

	if err := engine.Start(); err == nil {
		t.Fatal("Start succeeded, want probe error")
	}
	if err := engine.Acquire(false); err == nil {
		t.Fatal("Acquire succeeded, want probe error")
	}
	settle()
	if got := backend.snapshot(); len(got) != 0 {
		t.Fatalf("calls = %v, want none", got)
	}
	engine.Stop()
}

// TestAcquireFailureWarnsOnce: a backend that fails at acquire time logs one
// warning and leaves the system idle instead of failing the run.
func TestAcquireFailureWarnsOnce(t *testing.T) {
	backend := &fake{acquireErr: errors.New("kernel said no")}
	logs := &logBuffer{}
	engine := newEngine(logs.logf, backend.platform(true))

	if err := engine.Acquire(false); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	waitFor(t, "first attempt", func() bool { return len(backend.snapshot()) == 1 })
	// The keeper is idle again, so this second attempt is not coalesced away.
	if err := engine.Acquire(false); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	waitFor(t, "second attempt", func() bool { return len(backend.snapshot()) == 2 })
	settle()

	if engine.Held() {
		t.Fatal("Held() = true after failed acquire")
	}
	lines := logs.all()
	if len(lines) != 1 || !strings.Contains(lines[0], "kernel said no") {
		t.Fatalf("logs = %v, want exactly one 'kernel said no' line", lines)
	}
	engine.Stop()
}

// TestUnsupportedDisplayIsDroppedWithOneWarning: a display request on a
// backend without display support degrades to the system hold.
func TestUnsupportedDisplayIsDroppedWithOneWarning(t *testing.T) {
	backend := &fake{}
	logs := &logBuffer{}
	engine := newEngine(logs.logf, backend.platform(false))

	if err := engine.Acquire(true); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	waitFor(t, "acquire", func() bool { return engine.Held() })
	if err := engine.Acquire(true); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	settle()

	if got, want := backend.snapshot(), []string{"acquire:system"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v (display must be dropped)", got, want)
	}
	lines := logs.all()
	if len(lines) != 1 || !strings.Contains(lines[0], "display keep-alive") {
		t.Fatalf("logs = %v, want exactly one display warning", lines)
	}
	engine.Stop()
}

// TestAcquireAfterStopIsRefused: a session that has shut down never re-arms.
func TestAcquireAfterStopIsRefused(t *testing.T) {
	backend := &fake{}
	engine := newEngine(nil, backend.platform(true))

	if err := engine.Acquire(false); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	waitFor(t, "acquire", func() bool { return engine.Held() })
	engine.Stop()
	settle()

	if err := engine.Acquire(false); err == nil {
		t.Fatal("Acquire after Stop succeeded, want error")
	}
	got := backend.snapshot()
	want := []string{"acquire:system", "release"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
}

func TestParseSettings(t *testing.T) {
	tests := []struct {
		name     string
		settings map[string]any
		want     Settings
	}{
		{name: "missing key", settings: map[string]any{}, want: Settings{Enabled: true}},
		{name: "nil settings", settings: nil, want: Settings{Enabled: true}},
		{
			name:     "wrong container type",
			settings: map[string]any{SettingsKey: "on"},
			want:     Settings{Enabled: true},
		},
		{
			name:     "wrong field types keep defaults",
			settings: map[string]any{SettingsKey: map[string]any{"enabled": "yes", "display": 1}},
			want:     Settings{Enabled: true},
		},
		{
			name:     "full override",
			settings: map[string]any{SettingsKey: map[string]any{"enabled": false, "display": true}},
			want:     Settings{Enabled: false, Display: true},
		},
		{
			name:     "display only",
			settings: map[string]any{SettingsKey: map[string]any{"display": true}},
			want:     Settings{Enabled: true, Display: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParseSettings(tt.settings); got != tt.want {
				t.Fatalf("ParseSettings(%v) = %+v, want %+v", tt.settings, got, tt.want)
			}
		})
	}
}
