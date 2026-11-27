package diag

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// captureStderr swaps os.Stderr for a pipe and returns what was written to
// it. Logf must never write there — the host forwards an extension's stderr
// onto the terminal the TUI is drawn on — so the pipe exists to fail the
// test if that ever changes.
func captureStderr(t *testing.T, run func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stderr
	os.Stderr = writer
	defer func() { os.Stderr = original }()
	run()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	var captured strings.Builder
	if _, err := io.Copy(&captured, reader); err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	return captured.String()
}

// The host and the SDK may already hold the extension log open and have
// written to it: a pig-pwr line must join the end of what is there, never
// truncate or overwrite it.
func TestLogfAppendsToALogAlreadyOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pig-ext-test.log")
	// What the host's copy of the process's stderr already put there.
	if err := os.WriteFile(path, []byte("host line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(extLogEnv, path)
	t.Setenv(extLogCreateEnv, "")

	Logf("armed with %s", "SetThreadExecutionState (Windows)")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const want = "host line\npig-pwr: armed with SetThreadExecutionState (Windows)\n"
	if string(data) != want {
		t.Errorf("log = %q, want %q", data, want)
	}
}

// A fused extension's log is named before it exists: PIG_EXT_LOG_CREATE
// grants creating it on the first write.
func TestLogfCreatesTheLogWhenGranted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pig-ext-fused.log")
	t.Setenv(extLogEnv, path)
	t.Setenv(extLogCreateEnv, "1")

	Logf("pig-bg-tasks busy-watch ended")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const want = "pig-pwr: pig-bg-tasks busy-watch ended\n"
	if string(data) != want {
		t.Errorf("log = %q, want %q", data, want)
	}
}

// No log named, or one that cannot be opened: the line is dropped. Under no
// circumstance does it reach stderr.
func TestLogfNeverWritesToStderr(t *testing.T) {
	t.Setenv(extLogCreateEnv, "")

	t.Run("no log named", func(t *testing.T) {
		t.Setenv(extLogEnv, "")
		if captured := captureStderr(t, func() { Logf("armed with %s", "caffeinate") }); captured != "" {
			t.Errorf("stderr = %q, want empty", captured)
		}
	})

	t.Run("log cannot be opened", func(t *testing.T) {
		t.Setenv(extLogEnv, filepath.Join(t.TempDir(), "no", "such", "directory", "log"))
		if captured := captureStderr(t, func() { Logf("armed with %s", "caffeinate") }); captured != "" {
			t.Errorf("stderr = %q, want empty", captured)
		}
	})
}
