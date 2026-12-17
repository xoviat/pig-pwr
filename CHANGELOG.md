# Changelog

## [0.2.3] - 2026-12-17

- **Thirty-second release grace for the last hold reason**: when every reason
drops (a settled run with no task running, or the last background task
finishing), the platform release is delayed by 30 s instead of firing
immediately, and a reason that comes back inside the window — the resume turn
a task's completion queues, which re-takes the run reason milliseconds later
— cancels it. Releasing instantly raced that resume: the idle timer had
already expired during the hold, so Windows began an idle sleep ~73 ms after
the release (before the completion notification had even landed), suspended
the resume's in-flight request, and slept until woken by hand; the session
woke to `Error: Request timed out.` and then `getaddrinfo ENOTFOUND
openrouter.ai` on the next attempt. `session_shutdown` and `Clear` still
release immediately — a session that is over has no resume to protect.

## [0.2.2] - 2026-11-28

- **Link endpoint follows pig-bg-tasks' hashed fallback** (plugin ≥ 0.3.7):
  when the readable `<os temp dir>/pig-sandbox-<safe id>.sock` name would
  overrun the platform's socket-address cap (a long session id, or a temp dir
  as deep as macOS's `$TMPDIR`), the plugin now binds a salted sha256 of the
  id instead of refusing. `internal/bgtasks` derives the very same name —
  readable first, then `p<16 hex>.sock`, shrinking to the bytes the temp dir
  leaves (never below 8 hex), both ends salted with the plugin's constant —
  so the busy-watch still meets the plugin where it listens; only a temp dir
  so deep that even the minimum hashed name cannot fit gets no link, refused
  identically on both sides, as before.
- The package now carries `repository`/`bugs`/`homepage` pointing at
  <https://github.com/xoviat/pig-pwr>.

## [0.2.1] - 2026-11-27

- **Diagnostics no longer touch stderr**: the host forwards an extension's
  stderr onto the terminal, where the `pig-pwr:` lines landed on top of the
  TUI. Every diagnostic now goes to the extension log (`PIG_EXT_LOG`) the
  host already keeps for load and crash diagnostics — opened `O_APPEND` like
  the host's and the SDK's handles, so concurrent writers never clobber each
  other — and is dropped, not printed, when no log is named.

## [0.2.0] - 2026-11-25

- **Background-task holds via pig-bg-tasks' busy events**: at `session_start`
  pig-pwr now subscribes to the plugin's link socket for this session
  (`<os temp dir>/pig-sandbox-<safe session id>.sock`,
  `{"v":1,"op":"watch-tasks"}`) and keeps the machine awake while the plugin
  reports a running task — a background command still running after the turn
  settles no longer lets the machine sleep mid-work. The subscription **is**
  the feature detection: a session without the plugin has no socket, and a
  plugin older than 0.3.5 refuses with `unknown op "watch-tasks"`; either way
  pig-pwr logs one line and only the run's hold applies. No install or version
  inspection anywhere. The dial window is 30 s (the plugin starts its
  listener inside its own `session_start`, in the host's order), the ack's
  busy snapshot holds immediately, and a closed subscription drops the reason
  so a stale busy state cannot hold.
- **Two hold reasons, combined before the platform** (`internal/awake/reasons.go`):
  the agent run and pig-bg-tasks' busy state are independent, so
  `agent_settled` no longer releases a hold the background tasks still need,
  and only the last reason down lets the machine sleep. The `⚡` footer line
  follows the combined state; `pig-pwr.display` applies per reason.
- New `internal/bgtasks` client — endpoint derivation mirroring the Rust
  `safe_id`/`socket_dir`, handshake, event stream — tested against a real
  AF_UNIX server (ack snapshot, both flip directions, link close, refusal
  reporting, absent-socket give-up, prompt stop) plus an opt-in live probe of
  a real session (`PIG_PWR_LIVE_LINK=1`). `internal/awake` gains the
  reason-combination tests; `npm test`/CI now cover `./internal/...`.
- The `/pig-pwr` status command is removed; the `⚡` footer line is the status
  surface.

## [0.1.1] - 2026-11-21

- The held status line is now the `⚡` icon instead of the full
  `pig-pwr: keeping the system awake` sentence.

## [0.1.0] - 2026-11-19

- Initial release as a PiG Package (`pig install npm:pig-pwr`).
- Keep the system awake between `agent_start` and `agent_settled`, and release
  on settle, abort, error, `/reload`, `session_shutdown`, and process exit.
- Cross-platform backends: `SetThreadExecutionState` (Windows), `caffeinate`
  (macOS), `systemd-inhibit` (Linux); one warning and a no-op anywhere else.
- Settings: `pig-pwr.enabled` (default `true`) and `pig-pwr.display` (default
  `false`, Windows/macOS only).
- `/pig-pwr` status command and a footer status line while held.
