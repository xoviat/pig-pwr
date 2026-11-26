# pig-pwr — keep-the-computer-awake extension plan

An extension that holds off automatic idle suspend while a Pig run is working
(`SetThreadExecutionState` on Windows, `caffeinate` on macOS,
`systemd-inhibit` on Linux), so the machine does not sleep mid-turn. Ships as
an npm PiG Package (`pig install npm:pig-pwr`).

## Goal

Prevent automatic idle suspend while an agent run is active (`agent_start` →
`agent_settled`), and release the state on every exit path so the machine can
sleep normally once Pig is idle or gone.

Non-goals:

- No display keep-alive by default (`ES_DISPLAY_REQUIRED` is opt-in).
- No host/stock PiG change; this lives entirely in the extension boundary.
- No forced-awake override of user-initiated sleep, lid close, or power policy.

## Why an extension is enough

Pig extensions are external programs (Go, Python, Rust, Node, Lisp) on the
subprocess wire. `SetThreadExecutionState` is system-wide regardless of which
process calls it, so the extension subprocess can set it directly. Upstream Pi
has no equivalent (`setThreadExecutionState` / `powerSaveBlocker` appear
nowhere in `.upstream/current`), so this is an additive, product-neutral
mechanism selected by loading the extension — within the extension boundary,
no `docs/additive-features.md` or `DIVERGENCES.md` entry needed for a
personal extension outside stock.

## Chosen language

**Go** (factory `func Extension() *sdk.Extension`), packaged as an npm PiG
Package. Rejected Python: it works, but a Go factory is PiG's preferred
extension language, `pig extension init --lang go` scaffolds it, it builds
offline against the staged SDK, it can ship a Piglet Binary later (Go only),
and the OS calls need no FFI module — `syscall` reaches
`kernel32.SetThreadExecutionState`, `caffeinate` and `systemd-inhibit` are
child processes, all with zero third-party dependencies.

## npm packaging

The repository root is the npm Package; the extension is one member under
`extensions/`:

- `package.json` carries the `pig-package` keyword (the pi-in-go.dev catalog
  reads `name`, `version`, `description`, keyword) and
  `"pi": { "extensions": ["extensions/*"] }`.
- `files` ships only `extensions/`, `README.md`, `LICENSE`, `CHANGELOG.md`.
- Publish with `pig package publish . --to npm --yes` (or plain `npm publish`;
  `prepublishOnly` runs the tests and `pig package validate .`).
- Consumers install with `pig install npm:pig-pwr`; the Go extension builds on
  first use from the materialized source, so the host needs a Go toolchain.
- CI (`.github/workflows/ci.yml`) tests on Windows/macOS/Ubuntu, cross-compiles
  every backend, validates the Package, builds the extension, and dry-runs
  `npm pack`.

## Behavior contract

| Trigger | Action |
|---|---|
| `session_start` | arm the mechanism (keeper goroutine; dedicated locked OS thread on Windows), warn once when this OS has no backend |
| `agent_start` (or `before_agent_start`) | hold: `SetThreadExecutionState(ES_CONTINUOUS \| ES_SYSTEM_REQUIRED)` / `caffeinate -i` / `systemd-inhibit --what=sleep:idle` |
| `agent_settled` | release |
| abort / run error | same clear as `agent_settled` (settlement fires either way) |
| `session_shutdown`, extension reload | clear and join the keeper |
| process exit | OS clears automatically (Windows: thread termination; macOS/Linux: child watches the extension pid), but clear explicitly first |

Definitions:
- "Working" = a run is active, `agent_start` → `agent_settled`, including long
  tool executions. Narrower scopes (per-tool) would set/clear inside the tool.
- Polling `ctx.isIdle()` is the fallback if a future mode emits no lifecycle
  events; start with events.

## Critical implementation rules

1. **One owner, not per-handler calls.** On Windows the execution state belongs
   to the calling thread and vanishes when that thread exits; on macOS and
   Linux the hold is a child process. Everything therefore runs on one keeper
   goroutine created at `session_start` that locks its OS thread for life and
   applies set/clear requests from a signal channel (`internal/awake/keeper.go`).
   Never call the platform from a fire-and-forget worker that can die early.
2. **Clear on every exit path.** `/reload` may not kill the process at once; a
   stuck hold means a machine that never sleeps after Pig exits. Clear in
   `session_shutdown`, and give the OS its own backstop: Windows drops the
   thread state at process exit, and the macOS/Linux child watches the
   extension's pid and exits within seconds if it dies hard.
3. **Fail soft.** Missing `kernel32`, missing `caffeinate`/`systemd-inhibit`,
   an unsupported OS, or a zero return log one warning and no-op; the
   extension must never break the run it is watching.
4. **No blocking work on handlers.** The handler records the wanted state,
   wakes the keeper, and returns; the keeper does the OS work (a process
   spawn plus a sub-second early-exit check lives off the handler path).
5. **Idempotence.** Repeated `agent_start` without a settle re-arms
   unconditionally (same flags, harmless) and only a true `agent_settled`
   clears; a display change while held re-arms with the new flags.

## Windows flags

```text
ES_CONTINUOUS       0x80000000   # state persists until cleared
ES_SYSTEM_REQUIRED  0x00000001   # block idle suspend
ES_DISPLAY_REQUIRED 0x00000002   # also keep display on (opt-in setting)
```

What it does: resets the idle timer and blocks *automatic* suspend.
What it does not do: override user sleep, lid close, or policy-forced sleep.

## Settings

Two optional settings under the top-level `pig-pwr` key, read from the host's
effective settings (`ctx.GetSettings()`):

```json
{
  "pig-pwr": {
    "enabled": true,
    "display": false
  }
}
```

Stock-neutral: behavior activates only because the user loads the extension.

## Cross-platform stance

| Platform | Backend | Display keep-alive |
|---|---|---|
| Windows | `SetThreadExecutionState` via `syscall` on a locked OS thread | yes (`display = true`) |
| macOS | `caffeinate -i` (`-d` for display) child process + pid watch | yes |
| Linux | `systemd-inhibit --what=sleep:idle` child process + pid watch | no (logind has none; dropped with one warning) |
| other | none | no-op |

No backend: log once at `session_start`, no-op thereafter.

## Lifecycle / reliability checks

- Ordered evidence: assert the hold is observed between `agent_start` and
  `agent_settled`, and released after settle (fake backend records the call
  sequence, not just final state) — `internal/awake/awake_test.go`.
- Aborted run clears. Extension reload clears. `session_shutdown` clears, even
  mid-hold. Acquire after `Stop` is refused.
- Handler failure must not fail the emission — catch, log, continue.
- Fail-soft paths covered: probe failure, acquire failure (warns once),
  unsupported display, settings wrong types.
- Long run (multi-minute tool) keeps the hold set the whole time.
- CI cross-compiles every backend so a platform file cannot rot.
- Manual probe still outstanding: run a long turn, confirm the machine stays
  up (`powercfg /requests` on Windows, `caffeinate -as` on macOS,
  `systemd-inhibit --list` on Linux), confirm sleep resumes after settle.

## File layout

```text
pig-pwr/
  PLAN.md                    # this document
  README.md                  # install/usage/settings/caveats
  LICENSE, CHANGELOG.md
  package.json               # npm Package: pig-package keyword, pi.extensions
  .github/workflows/ci.yml   # 3-OS tests + package validation + npm pack
  extensions/pig-pwr/        # the Go extension (identity: pig-pwr)
    go.mod                   # no third-party deps; SDK resolved by pig
    extension.go             # factory: events, settings, status, command
    internal/awake/
      awake.go               # Platform type, settings parsing
      engine.go              # arm / acquire / release / stop, fail-soft
      keeper.go              # the one goroutine that may touch the OS
      exec_unix.go           # process-group start/kill + pid watch helper
      platform_windows.go    # SetThreadExecutionState
      platform_darwin.go     # caffeinate
      platform_linux.go      # systemd-inhibit
      platform_other.go      # probe fails, everything no-ops
      awake_test.go          # call-sequence tests with a fake backend
```

## Implementation steps

1. ✅ Scaffold the Go extension (`pig extension init --lang go`) with a
   `session_start` handler; verify with `pig -e extensions/pig-pwr` and
   `/reload`.
2. ✅ Platform backends behind one `Platform` interface: `platform_windows.go`,
   `platform_darwin.go`, `platform_linux.go`, `platform_other.go`.
3. ✅ Keeper goroutine (locked OS thread on Windows); handlers only record the
   wanted state and wake it.
4. ✅ Wire `agent_start` / `agent_settled` / `session_shutdown`.
5. ✅ Tests: fake backend asserts the set/clear sequence across start, settle,
   re-arm, abort/shutdown, plus fail-soft and settings parsing.
6. ⬜ Manual probe on each OS (see Lifecycle / reliability checks).
7. ✅ Settings plumbing (`enabled`, `display`) with fail-soft defaults.
8. ✅ README with the caveat list (per-thread semantics, what it does not
   override, platform table, npm publish flow).
9. ⬜ Publish: `npm test && pig package validate . && pig package publish .
   --to npm --yes` (first publish is manual: `npm login`, and add
   `repository`/`bugs`/`homepage` first if npm trusted publishing is wanted).
10. ✅ pig-bg-tasks busy-watch: subscribe to the plugin's link socket at
    `session_start` (`internal/bgtasks`); detection **is** the subscription —
    no socket (plugin absent) or a refused `watch-tasks` (plugin < 0.3.5)
    means no background hold — and the busy state becomes a second hold
    reason combined with the run (`internal/awake/reasons.go`), so releasing
    one never releases the other. Removed the `/pig-pwr` status command while
    reworking the status line (0.2.0).

## Open questions

- ~~Busy-count vs. re-set-unconditional~~ — answered: runs serialize, and the
  keeper coalesces requests, so re-set unconditionally on `agent_start` and
  clear only on `agent_settled` (tested).
- Whether `before_agent_start` is worth the earlier arming (it can be
  rejected, emitting no `agent_start`); default to `agent_start`.
- Display keep-alive default: keep `false`. Linux has no display backend;
  worth a DBus helper process later if wanted.
- Repository URL for `package.json` (`repository`, `bugs`, `homepage`) before
  the first `npm publish`; unscoped name `pig-pwr` was free at planning time.
- Optional: prebuilt per-platform binaries in npm (the `@pi-in-go/pig`
  launcher pattern) so consumers need no Go toolchain on first use.
