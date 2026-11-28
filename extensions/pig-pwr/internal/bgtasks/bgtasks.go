// Package bgtasks subscribes to a pig-bg-tasks session's task busy-state
// notifications over the plugin's own link socket.
//
// The wire is one JSON object per line on this session's link socket —
// `<os temp dir>/pig-sandbox-<safe session id>.sock`, or the plugin's
// salted-hash fallback (`p<hash>`) when that name would overrun the
// platform's socket-address cap:
//
//	{"v":1,"op":"watch-tasks"}                       ← this request
//	{"v":1,"ok":true,"busy":true|false}              ← the ack snapshot
//	{"v":1,"event":"task-busy","busy":true|false}    ← one frame per flip
//
// The subscription doubles as the capability probe: a host without the
// pig-bg-tasks plugin has no socket at all, and a plugin too old for the
// `watch-tasks` op answers with a refused ack. Either way [Subscribe]
// fails, and the caller simply never holds the machine awake for
// background tasks — detection and feature-gating are the same attempt.
package bgtasks

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ProtocolVersion is the link wire version pig-bg-tasks speaks; the server
// refuses any other with `unsupported link version`.
const ProtocolVersion = 1

// Defaults for the zero value of [Options].
const (
	// DefaultDialWindow bounds the wait for the link socket to appear:
	// pig-bg-tasks starts its listener inside its own session_start, whose
	// order relative to this extension's is the host's to choose.
	DefaultDialWindow = 30 * time.Second
	// DefaultDialInterval is the pause between dial attempts.
	DefaultDialInterval = 500 * time.Millisecond
	// DefaultAckTimeout bounds the handshake (request write + ack read).
	DefaultAckTimeout = 5 * time.Second
)

// ErrStopped reports that the caller closed [Options.Stop] while Subscribe
// was still waiting for the socket. The caller asked for this, so it is
// not a failure to report.
var ErrStopped = errors.New("subscription attempt stopped")

const (
	// maxEndpointBytes mirrors the Rust link's MAX_ENDPOINT_BYTES: an
	// endpoint at or over this length cannot bind or connect (Windows
	// AF_UNIX `sun_path` is 108 bytes including the terminator, macOS's
	// usable `sun_path` is 103), so both ends refuse a name over it.
	maxEndpointBytes = 100
	// endpointSalt is the plugin-constant prefix (pig-bg-tasks'
	// ENDPOINT_SALT) mixed into the session id before hashing, so the
	// shortened name stays in that plugin's own namespace and can never
	// collide with another extension's socket derived from the same id.
	endpointSalt = "pig-bg-tasks.link.endpoint.v1:"
	// minHashedHex is the shortest hashed name a shrink may land on:
	// `p` + 8 hex chars (32 bits of the salted id) — far more concurrent
	// sessions than one machine can run, and below this the endpoint
	// stays over the cap and is refused.
	minHashedHex = 8
)

// Endpoint derives this session's link socket exactly as pig-bg-tasks
// does: the readable `<os temp dir>/pig-sandbox-<safe id>.sock` while that
// name fits the platform's socket-address cap, otherwise the plugin's
// salted-hash fallback (`p<sha256(ENDPOINT_SALT‖id)…>` shrunk to the
// bytes the temp dir leaves). Both ends derive the path from the session
// id alone through this same function; the location is agreed on, never
// passed.
func Endpoint(sessionID string) string {
	return endpointIn(os.TempDir(), sessionID)
}

// endpointIn is [Endpoint] against an explicit socket directory — the seam
// tests use to shape over-long ids and deep temp dirs without touching the
// process-global environment. It never touches the filesystem.
func endpointIn(dir, sessionID string) string {
	// Readable name first: the id stays visible in the path whenever it
	// fits (the normal case — uuids fit a shallow temp dir).
	readable := filepath.Join(dir, "pig-sandbox-"+safeID(sessionID)+".sock")
	if fits(readable) {
		return readable
	}
	// Salted hash of the id, shrunk to whatever bytes this directory
	// leaves. Deterministic and derived on both ends, so pig-pwr and
	// pig-bg-tasks still meet; the salt keeps the name in that plugin's
	// own namespace.
	sum := sha256.Sum256([]byte(endpointSalt + sessionID))
	hexID := hex.EncodeToString(sum[:])
	// `p` + 16 hex + `.sock` (22 bytes) while there is room for it…
	if full := filepath.Join(dir, "p"+hexID[:16]+".sock"); fits(full) {
		return full
	}
	// …then the hash alone, shrinking to the room the dir leaves, never
	// below minHashedHex characters.
	for keep := 15; keep >= minHashedHex; keep-- {
		if name := filepath.Join(dir, "p"+hexID[:keep]); fits(name) {
			return name
		}
	}
	// Even the minimum does not fit this temp dir: hand back a name that
	// cannot bind — both ends refuse it identically (no link at all,
	// rather than two ends meeting at different paths).
	return filepath.Join(dir, "p"+hexID[:minHashedHex])
}

// fits mirrors the Rust link's fits: a path at or over maxEndpointBytes
// bytes cannot bind or connect, so it is refused on both ends instead of
// being dialed.
func fits(path string) bool {
	return len(path) < maxEndpointBytes
}

// safeID mirrors the Rust link's safe_id: only [0-9A-Za-z_-] survive, and
// an empty id becomes "-", so a hostile session id cannot escape the
// socket directory.
func safeID(sessionID string) string {
	var b strings.Builder
	b.Grow(len(sessionID))
	for _, r := range sessionID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "-"
	}
	return b.String()
}

// Options tunes one Subscribe attempt. Its zero value uses the defaults
// and never aborts early.
type Options struct {
	// DialWindow bounds the wait for the socket to exist.
	DialWindow time.Duration
	// DialInterval is the pause between dial attempts.
	DialInterval time.Duration
	// AckTimeout bounds the handshake once a dial succeeds.
	AckTimeout time.Duration
	// Stop, when closed, abandons the attempt with ErrStopped. A nil
	// channel never stops it.
	Stop <-chan struct{}
}

func (o Options) withDefaults() Options {
	if o.DialWindow <= 0 {
		o.DialWindow = DefaultDialWindow
	}
	if o.DialInterval <= 0 {
		o.DialInterval = DefaultDialInterval
	}
	if o.AckTimeout <= 0 {
		o.AckTimeout = DefaultAckTimeout
	}
	return o
}

// Subscribe dials endpoint and asks for this session's task busy-state
// notifications. It retries until the socket appears (pig-bg-tasks may
// start its listener after this extension's session_start), then performs
// the handshake: a refused or malformed ack is returned as an error and
// the connection is closed, so the caller learns *why* the plugin could
// not be subscribed to instead of guessing.
func Subscribe(endpoint string, opts Options) (*Watch, error) {
	opts = opts.withDefaults()
	deadline := time.Now().Add(opts.DialWindow)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, fmt.Errorf("no pig-bg-tasks link at %s (plugin not installed, or its link is down): %w", endpoint, io.ErrUnexpectedEOF)
		}
		dialTimeout := time.Second
		if remaining < dialTimeout {
			dialTimeout = remaining
		}
		conn, err := net.DialTimeout("unix", endpoint, dialTimeout)
		if err == nil {
			return handshake(conn, endpoint, opts)
		}
		timer := time.NewTimer(opts.DialInterval)
		select {
		case <-opts.Stop:
			timer.Stop()
			return nil, ErrStopped
		case <-timer.C:
		}
	}
}

// handshake sends the request and reads the ack, keeping the buffered
// reader so no event frame that follows the ack is lost.
func handshake(conn net.Conn, endpoint string, opts Options) (*Watch, error) {
	closeWithError := func(err error) (*Watch, error) {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(opts.AckTimeout))
	request := fmt.Sprintf(`{"v":%d,"op":"watch-tasks"}`, ProtocolVersion)
	if _, err := io.WriteString(conn, request+"\n"); err != nil {
		return closeWithError(fmt.Errorf("pig-bg-tasks link %s: write request: %w", endpoint, err))
	}
	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	if err != nil {
		return closeWithError(fmt.Errorf("pig-bg-tasks link %s: read ack: %w", endpoint, err))
	}
	var ack struct {
		OK    bool   `json:"ok"`
		Busy  bool   `json:"busy"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &ack); err != nil {
		return closeWithError(fmt.Errorf("pig-bg-tasks link %s: malformed ack %q: %w", endpoint, strings.TrimSpace(line), err))
	}
	if !ack.OK {
		// The interesting case: an old plugin answers `unknown op
		// "watch-tasks"`, a saturated one refuses with its cap.
		return closeWithError(fmt.Errorf("pig-bg-tasks link %s refused the busy subscription: %s", endpoint, ack.Error))
	}
	// Handshake over: the connection now blocks on events, not deadlines.
	_ = conn.SetDeadline(time.Time{})
	return &Watch{Busy: ack.Busy, conn: conn, r: reader}, nil
}

// Watch is one established subscription. Busy is the state the ack
// snapshotted; [Watch.Next] delivers every flip after it.
type Watch struct {
	// Busy is the busy state at subscribe time, so a task already running
	// counts from the first moment.
	Busy bool

	conn net.Conn
	r    *bufio.Reader
}

// Next blocks for the next task-busy flip. ok is false once the link has
// closed the subscription (or the connection failed): the busy state is
// then unknown and the caller must stop holding for it. A frame that is
// not a `task-busy` event is skipped rather than fatal — this
// subscription announces exactly two states, absolutely.
func (w *Watch) Next() (busy bool, ok bool) {
	for {
		line, err := w.r.ReadString('\n')
		if err != nil {
			return false, false
		}
		var event struct {
			Event string `json:"event"`
			Busy  bool   `json:"busy"`
		}
		if json.Unmarshal([]byte(line), &event) != nil || event.Event != "task-busy" {
			continue
		}
		return event.Busy, true
	}
}

// Close ends the subscription; the link drops this watcher and stops
// sending. It is safe to call from any goroutine and more than once.
func (w *Watch) Close() error {
	return w.conn.Close()
}
