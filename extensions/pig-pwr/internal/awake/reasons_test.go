package awake

import (
	"errors"
	"reflect"
	"testing"
)

// states records every status report the Reasons combiner emits.
type states struct {
	held []bool
}

func (s *states) onChange(held bool) { s.held = append(s.held, held) }

// waitForCalls waits until the backend has recorded at least n calls: the
// combiner only records intent, and the keeper applies it asynchronously.
func waitForCalls(t *testing.T, backend *fake, n int) {
	t.Helper()
	waitFor(t, "platform calls", func() bool { return len(backend.snapshot()) >= n })
}

// TestReasonsCombineRunAndTasks is the contract of the two hold reasons:
// the run and pig-bg-tasks' busy state are independent, so releasing one
// while the other is up must not release the platform hold, and only the
// last reason down lets the machine sleep.
func TestReasonsCombineRunAndTasks(t *testing.T) {
	backend := &fake{}
	engine := newEngine(nil, backend.platform(true))
	report := &states{}
	reasons := NewReasons(engine, report.onChange)

	reasons.Set(ReasonRun, true, false)
	waitForCalls(t, backend, 1)
	if got, want := backend.snapshot(), []string{"acquire:system"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}

	// The task subscription goes busy while the run is still going: the
	// hold is already up with the same flags, so nothing is re-armed.
	reasons.Set(ReasonTasks, true, false)
	settle()
	if got, want := backend.snapshot(), []string{"acquire:system"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls after tasks-up = %v, want no new call %v", got, want)
	}
	if !reasons.Held() {
		t.Fatal("Held() = false while both reasons are up")
	}

	// The run settles — but a background task is still running, so the
	// machine must stay awake (this is the case a plain Release breaks).
	reasons.Set(ReasonRun, false, false)
	settle()
	if got, want := backend.snapshot(), []string{"acquire:system"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls after run settles = %v, want no release while tasks are busy", got)
	}
	if !reasons.Held() {
		t.Fatal("Held() = false while the task reason is still up")
	}

	// The last reason down releases.
	reasons.Set(ReasonTasks, false, false)
	waitForCalls(t, backend, 2)
	if got, want := backend.snapshot(), []string{"acquire:system", "release"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	if want := []bool{true, false}; !reflect.DeepEqual(report.held, want) {
		t.Fatalf("status reports = %v, want %v", report.held, want)
	}
}

// TestReasonsTasksAloneHold: a busy background task with no run in
// flight holds the machine by itself — the reason pig-bg-tasks adds.
func TestReasonsTasksAloneHold(t *testing.T) {
	backend := &fake{}
	engine := newEngine(nil, backend.platform(true))
	report := &states{}
	reasons := NewReasons(engine, report.onChange)

	reasons.Set(ReasonTasks, true, false)
	waitForCalls(t, backend, 1)
	if got, want := backend.snapshot(), []string{"acquire:system"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	reasons.Set(ReasonTasks, false, false)
	waitForCalls(t, backend, 2)
	if want := []bool{true, false}; !reflect.DeepEqual(report.held, want) {
		t.Fatalf("status reports = %v, want %v", report.held, want)
	}
}

// TestReasonsDisplayFollowsTheActiveReason: `display` is per reason, so a
// reason that asks for it re-arms the hold with it, and the remaining
// reason keeps the hold (with its own flags) when the other one drops.
func TestReasonsDisplayFollowsTheActiveReason(t *testing.T) {
	backend := &fake{}
	engine := newEngine(nil, backend.platform(true))
	reasons := NewReasons(engine, nil)

	reasons.Set(ReasonRun, true, false)
	waitForCalls(t, backend, 1)
	reasons.Set(ReasonTasks, true, true) // tasks ask for the display
	waitForCalls(t, backend, 3)
	if got := backend.snapshot(); got[2] != "acquire:display" {
		t.Fatalf("third call = %q, want the display re-arm", got[2])
	}
	if want := []string{"acquire:system", "release", "acquire:display"}; !reflect.DeepEqual(backend.snapshot(), want) {
		t.Fatalf("calls = %v, want %v", backend.snapshot(), want)
	}

	// The run drops: tasks keep the hold, with the display it asked for.
	reasons.Set(ReasonRun, false, false)
	settle()
	if want := []string{"acquire:system", "release", "acquire:display"}; !reflect.DeepEqual(backend.snapshot(), want) {
		t.Fatalf("calls = %v, want the hold untouched", backend.snapshot())
	}
	reasons.Set(ReasonTasks, false, false)
	waitForCalls(t, backend, 4)
	if want := []string{"acquire:system", "release", "acquire:display", "release"}; !reflect.DeepEqual(backend.snapshot(), want) {
		t.Fatalf("calls = %v, want %v", backend.snapshot(), want)
	}
}

// TestReasonsFailSoftWithoutBackend: a host with no keep-awake backend
// never reports a hold and never calls into the platform, for either
// reason — pig-pwr stays invisible there.
func TestReasonsFailSoftWithoutBackend(t *testing.T) {
	backend := &fake{probeErr: errors.New("no backend here")}
	engine := newEngine(nil, backend.platform(true))
	report := &states{}
	reasons := NewReasons(engine, report.onChange)

	reasons.Set(ReasonRun, true, false)
	reasons.Set(ReasonTasks, true, true)
	settle()
	if reasons.Held() {
		t.Fatal("Held() = true with no backend")
	}
	if got := backend.snapshot(); len(got) != 0 {
		t.Fatalf("platform calls = %v, want none", got)
	}
	// Dropping the reasons with nothing held is still a no-op.
	reasons.Clear()
	settle()
	if got := backend.snapshot(); len(got) != 0 {
		t.Fatalf("platform calls after Clear = %v, want none", got)
	}
	if len(report.held) != 0 {
		t.Fatalf("status reports = %v, want none", report.held)
	}
}

// TestReasonsClearReleasesEveryReason: session_shutdown clears both
// reasons at once — one release, and the status line goes out with it.
func TestReasonsClearReleasesEveryReason(t *testing.T) {
	backend := &fake{}
	engine := newEngine(nil, backend.platform(true))
	report := &states{}
	reasons := NewReasons(engine, report.onChange)

	reasons.Set(ReasonRun, true, false)
	reasons.Set(ReasonTasks, true, false)
	waitForCalls(t, backend, 1)

	reasons.Clear()
	waitForCalls(t, backend, 2)
	if want := []string{"acquire:system", "release"}; !reflect.DeepEqual(backend.snapshot(), want) {
		t.Fatalf("calls = %v, want %v", backend.snapshot(), want)
	}
	if want := []bool{true, false}; !reflect.DeepEqual(report.held, want) {
		t.Fatalf("status reports = %v, want %v", report.held, want)
	}
}

// TestReasonsIdempotent: repeating a state the combiner already holds
// changes nothing — no platform call, no status flicker.
func TestReasonsIdempotent(t *testing.T) {
	backend := &fake{}
	engine := newEngine(nil, backend.platform(true))
	report := &states{}
	reasons := NewReasons(engine, report.onChange)

	reasons.Set(ReasonTasks, true, false)
	waitForCalls(t, backend, 1)
	for i := 0; i < 3; i++ {
		reasons.Set(ReasonTasks, true, false)
		reasons.Set(ReasonRun, false, false) // never held: must stay silent
	}
	settle()
	if want := []string{"acquire:system"}; !reflect.DeepEqual(backend.snapshot(), want) {
		t.Fatalf("calls = %v, want %v", backend.snapshot(), want)
	}
	if want := []bool{true}; !reflect.DeepEqual(report.held, want) {
		t.Fatalf("status reports = %v, want %v", report.held, want)
	}
}
