# pig-pwr

Keep the computer awake while a Pig run is active, so an automatic idle sleep
cannot interrupt a turn that is still working. Released the moment Pig goes
idle — and on every exit path, so the machine sleeps normally once the agent is
gone.

A PiG extension written in Go, published to npm as a PiG Package.

## Platform support

| Platform | Backend | System sleep | Display keep-alive |
|---|---|---|---|
| Windows | `SetThreadExecutionState` (kernel32) | yes | yes (`display = true`) |
| macOS | `caffeinate -i` (`-d` with `display`) | yes | yes (`display = true`) |
| Linux | `systemd-inhibit --what=sleep:idle` | yes | no (logind has no display inhibitor; a `display` request is dropped with one warning) |
| anything else | none | no-op | no-op |

Every backend fails soft: a missing tool or an unsupported OS logs one warning
at `session_start` and the extension stays a no-op. pig-pwr never breaks the
run it watches.

## Install

From npm, once published:

```bash
pig install npm:pig-pwr
```

From a checkout:

```bash
pig install ./pig-pwr            # records it in your settings
pig -e ./pig-pwr/extensions/pig-pwr   # or load it for one run
```

Then start a session (or `/reload`) and check the footer: while a run is
active the status line reads `pig-pwr: keeping the system awake`, and it clears
as soon as the run settles. `/pig-pwr` prints the backend, whether it is
holding, and the effective settings.

A Go extension builds on first use, so the host needs a Go toolchain
(`pig setup go` installs one). Later loads come from the build cache.

## Settings

Optional, read from the effective settings object (global or project) under the
top-level `pig-pwr` key:

```json
{
  "pig-pwr": {
    "enabled": true,
    "display": false
  }
}
```

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `true` | Master switch. `false` makes every handler a no-op. |
| `display` | `false` | Also keep the display on, where the backend supports it. |

Missing or wrongly typed values keep the defaults, so a bad setting cannot
break a session.

## Behavior contract

| Trigger | Action |
|---|---|
| `session_start` | arm the mechanism; warn once when this OS has no backend |
| `agent_start` | hold: block idle system suspend (and display, if enabled) |
| `agent_settled` | release (a run settles on abort and error too) |
| `session_shutdown`, `/reload` | clear, and join the owner goroutine |
| process exit | the OS clears it: Windows drops the thread's state, macOS/Linux children watch the extension's pid and exit with it |

"Working" means a run is active, `agent_start` → `agent_settled`, including
long tool executions.

## What it does not do

- It resets the idle timer and blocks *automatic* suspend. It does not override
  user-initiated sleep, lid close, or power policy.
- No forced-awake override: once Pig is idle, the machine sleeps normally.
- The hold is per-process-lifetime: a `pig` that is SIGKILLed still releases
  within seconds on macOS and Linux (the child watches the pid), and
  immediately on Windows (the state lives on a thread that dies with it).

## Development

```bash
npm test                                  # keeper/settings tests (offline)
npm run vet
go -C extensions/pig-pwr vet ./internal/awake/...   # same as npm run vet

# cross-compile every backend from any host
for t in windows/amd64 darwin/arm64 linux/amd64 freebsd/amd64; do
  GOOS=${t%/*} GOARCH=${t#*/} go -C extensions/pig-pwr build ./internal/awake/
done

pig install ./extensions/pig-pwr --validate-only --json   # build + register check
pig package validate . --json                             # Package manifest check
```

Layout:

```text
package.json                      # npm Package: keyword pig-package, pi.extensions
extensions/pig-pwr/               # the Go extension (identity: pig-pwr)
  extension.go                    # factory: event wiring, settings, status
  internal/awake/                 # platform backends + keeper goroutine
    keeper.go                     # the one goroutine that may touch the OS
    engine.go                     # arm/acquire/release/stop, fail-soft
    platform_windows.go           # SetThreadExecutionState on a locked OS thread
    platform_darwin.go            # caffeinate child + pid watch
    platform_linux.go             # systemd-inhibit child + pid watch
    platform_other.go             # probe fails, everything no-ops
    awake_test.go                 # call-sequence tests with a fake backend
```

## Publish

```bash
npm test && pig package validate .
pig package publish . --to npm            # dry run: validates and shows npm's tarball
pig package publish . --to npm --yes      # npm publish, your .npmrc and scripts apply
```

Plain `npm publish` works too; `prepublishOnly` runs the tests and
`pig package validate` first. The package carries the `pig-package` keyword, so
the pi-in-go.dev catalog picks it up on its next daily build. Add
`repository`/`bugs`/`homepage` to `package.json` before enabling npm trusted
publishing (provenance needs a repository).

## License

MIT
