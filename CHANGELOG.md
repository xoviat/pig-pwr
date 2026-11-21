# Changelog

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
