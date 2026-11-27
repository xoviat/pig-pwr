package diag

import (
	"fmt"
	"os"
)

// extLogEnv names the extension log the host keeps for this process: the
// host copies the process's stderr into that file, the SDK appends its own
// diagnostics to it, and load and crash diagnostics read it (PiG's
// coding/extension/host/subprocess/ext_log.go). extLogCreateEnv, set beside
// it for a fused extension, permits creating the log on the first write.
const (
	extLogEnv       = "PIG_EXT_LOG"
	extLogCreateEnv = "PIG_EXT_LOG_CREATE"
)

// Logf writes one "pig-pwr: ..." line to the extension log.
//
// It never writes to stderr: the host forwards an extension's stderr to the
// terminal, where the line lands on top of the TUI. The log may already be
// open — the host and the SDK both hold handles on it — so this opens with
// O_APPEND like they do: every write seeks to the end first, so no writer
// clobbers another's, and nothing is ever truncated. With no log named (no
// host started this process) or an unwritable one, the line is dropped: a
// missing diagnostic is not worth corrupting the screen for.
//
// It is exported for the extension's handlers: nothing outside this package
// writes diagnostics.
func Logf(format string, args ...any) {
	path := os.Getenv(extLogEnv)
	if path == "" {
		return
	}
	flags := os.O_WRONLY | os.O_APPEND
	if os.Getenv(extLogCreateEnv) == "1" {
		flags |= os.O_CREATE
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return
	}
	_, _ = file.Write([]byte(fmt.Sprintf("pig-pwr: "+format+"\n", args...)))
	_ = file.Close()
}
