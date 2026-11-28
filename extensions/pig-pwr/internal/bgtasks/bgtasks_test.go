package bgtasks

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLink is a stand-in for pig-bg-tasks' link server: it listens on a
// real AF_UNIX socket and lets each test decide what to answer.
type fakeLink struct {
	path string

	mu       sync.Mutex
	requests []string
}

// newFakeLink listens on a fresh socket and serves every connection with
// handle, which owns writing the reply (and may stream events after it).
// The directory is deliberately short: a Windows AF_UNIX address is
// capped near 108 bytes, and t.TempDir()'s test-name path can exceed it.
func newFakeLink(t *testing.T, handle func(conn net.Conn, request string)) *fakeLink {
	t.Helper()
	dir, err := os.MkdirTemp("", "ppw")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	path := filepath.Join(dir, "pig-sandbox-test.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		_ = os.RemoveAll(dir)
		t.Fatalf("listen %s: %v", path, err)
	}
	t.Cleanup(func() {
		_ = listener.Close()
		_ = os.RemoveAll(dir)
	})

	link := &fakeLink{path: path}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return // listener closed at test end
			}
			go func() {
				defer conn.Close()
				line, err := bufio.NewReader(conn).ReadString('\n')
				if err != nil {
					return
				}
				link.mu.Lock()
				link.requests = append(link.requests, strings.TrimSpace(line))
				link.mu.Unlock()
				handle(conn, strings.TrimSpace(line))
			}()
		}
	}()
	return link
}

func (l *fakeLink) recordedRequests() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.requests...)
}

// fast is a Subscribe option set that keeps the tests quick.
func fast(stop <-chan struct{}) Options {
	return Options{
		DialWindow:   2 * time.Second,
		DialInterval: 10 * time.Millisecond,
		AckTimeout:   2 * time.Second,
		Stop:         stop,
	}
}

// TestSubscribeStreamsFlips is the whole contract: the ack snapshots the
// state, every flip arrives on the same connection, and a closed link
// ends the subscription with ok=false instead of a hang.
func TestSubscribeStreamsFlips(t *testing.T) {
	link := newFakeLink(t, func(conn net.Conn, request string) {
		if _, err := conn.Write([]byte(`{"v":1,"ok":true,"busy":false}` + "\n")); err != nil {
			return
		}
		conn.Write([]byte(`{"v":1,"event":"task-busy","busy":true}` + "\n"))
		conn.Write([]byte(`{"v":1,"event":"task-busy","busy":false}` + "\n"))
		// Returning closes the connection: the subscription ends exactly
		// the way a stopping link ends it.
	})

	watch, err := Subscribe(link.path, fast(nil))
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer watch.Close()

	if watch.Busy {
		t.Fatal("ack busy = true, want the snapshot false")
	}
	requests := link.recordedRequests()
	if len(requests) != 1 || requests[0] != `{"v":1,"op":"watch-tasks"}` {
		t.Fatalf("requests = %q, want one watch-tasks request", requests)
	}

	if busy, ok := watch.Next(); !ok || !busy {
		t.Fatalf("first flip = (%v, %v), want (true, true)", busy, ok)
	}
	if busy, ok := watch.Next(); !ok || busy {
		t.Fatalf("second flip = (%v, %v), want (false, true)", busy, ok)
	}

	// The link closes the connection: the subscription is over, and the
	// caller learns it instead of waiting for a flip that cannot come.
	if _, ok := watch.Next(); ok {
		t.Fatal("Next after the link closed = ok, want false")
	}
}

// TestSubscribeAckSnapshotBusy: a task already running at subscribe time
// is in the ack, so the caller holds from the first moment.
func TestSubscribeAckSnapshotBusy(t *testing.T) {
	link := newFakeLink(t, func(conn net.Conn, _ string) {
		conn.Write([]byte(`{"v":1,"ok":true,"busy":true}` + "\n"))
	})

	watch, err := Subscribe(link.path, fast(nil))
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer watch.Close()
	if !watch.Busy {
		t.Fatal("ack busy = false, want true")
	}
}

// TestSubscribeRefusedIsReported: a plugin too old for `watch-tasks`
// answers `unknown op` — the failure must surface so the caller knows the
// plugin exists but does not support the subscription.
func TestSubscribeRefusedIsReported(t *testing.T) {
	link := newFakeLink(t, func(conn net.Conn, _ string) {
		conn.Write([]byte(`{"v":1,"ok":false,"error":"unknown op \"watch-tasks\""}` + "\n"))
	})

	watch, err := Subscribe(link.path, fast(nil))
	if watch != nil {
		watch.Close()
		t.Fatal("Subscribe returned a watch, want nil")
	}
	if err == nil || !strings.Contains(err.Error(), `unknown op "watch-tasks"`) {
		t.Fatalf("err = %v, want the server's refusal", err)
	}
}

// TestSubscribeMalformedAckIsReported: anything that is not the ack shape
// is an error, never a silently successful subscription.
func TestSubscribeMalformedAckIsReported(t *testing.T) {
	link := newFakeLink(t, func(conn net.Conn, _ string) {
		conn.Write([]byte("this is not JSON\n"))
	})

	if _, err := Subscribe(link.path, fast(nil)); err == nil || !strings.Contains(err.Error(), "malformed ack") {
		t.Fatalf("err = %v, want a malformed-ack error", err)
	}
}

// TestSubscribeWithoutPluginGivesUp: no socket (pig-bg-tasks not
// installed) means no subscription, after roughly the dial window — the
// detection failure this feature relies on.
func TestSubscribeWithoutPluginGivesUp(t *testing.T) {
	endpoint := filepath.Join(t.TempDir(), "pig-sandbox-absent.sock")
	start := time.Now()
	_, err := Subscribe(endpoint, Options{
		DialWindow:   200 * time.Millisecond,
		DialInterval: 20 * time.Millisecond,
	})
	elapsed := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "no pig-bg-tasks link") {
		t.Fatalf("err = %v, want a missing-link error", err)
	}
	if elapsed < 150*time.Millisecond {
		t.Fatalf("gave up after %v, want it to wait out the dial window", elapsed)
	}
}

// TestSubscribeStoppedIsNotAFailure: session_shutdown during the dial
// window abandons the attempt with ErrStopped, promptly.
func TestSubscribeStoppedIsNotAFailure(t *testing.T) {
	stop := make(chan struct{})
	close(stop)
	start := time.Now()
	_, err := Subscribe(filepath.Join(t.TempDir(), "pig-sandbox-absent.sock"), Options{
		DialWindow:   30 * time.Second,
		DialInterval: 10 * time.Millisecond,
		Stop:         stop,
	})
	if !errors.Is(err, ErrStopped) {
		t.Fatalf("err = %v, want ErrStopped", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("stopped attempt took %v, want it prompt", elapsed)
	}
}

// TestEndpointMatchesTheRustLink: both ends derive the socket path from
// the session id with the same character rules, or they never meet.
func TestEndpointMatchesTheRustLink(t *testing.T) {
	want := filepath.Join(os.TempDir(), "pig-sandbox-abc-123_.sock")
	if got := Endpoint("abc-123_"); got != want {
		t.Fatalf("Endpoint = %q, want %q", got, want)
	}
	// Path characters are replaced one-for-one, exactly as safe_id does.
	if got := Endpoint("a b/../c"); got != filepath.Join(os.TempDir(), "pig-sandbox-a-b----c.sock") {
		t.Fatalf("Endpoint(hostile id) = %q", got)
	}
	// An empty session id becomes "-", never an empty file name.
	if got := Endpoint(""); got != filepath.Join(os.TempDir(), "pig-sandbox--.sock") {
		t.Fatalf("Endpoint(empty) = %q", got)
	}
}

// The salt must match the Rust ENDPOINT_SALT exactly: both ends hash
// salt‖session id, so a divergence here means no socket on the other side.
const wantEndpointSalt = "pig-bg-tasks.link.endpoint.v1:"

// saltedHex is sha256(wantEndpointSalt‖sessionID) in lowercase hex —
// recomputed in the test rather than calling the production helper, so a
// bug in endpointIn cannot hide behind itself.
func saltedHex(sessionID string) string {
	h := sha256.Sum256([]byte(wantEndpointSalt + sessionID))
	return hex.EncodeToString(h[:])
}

// TestEndpointHashedFallbackForOverLongIDs: when the readable name would
// overrun the socket-address cap (a long id, or a deep temp dir), the
// plugin falls back to a salted hash of the id — pig-pwr must derive the
// very same name or the busy-watch dials a socket nobody bound.
func TestEndpointHashedFallbackForOverLongIDs(t *testing.T) {
	id := strings.Repeat("x", 200)
	dir := strings.Repeat("d", 30)
	got := endpointIn(dir, id)

	// The fallback is the salted hash, not the raw id: `p` + 16 hex +
	// `.sock`, under the cap, deterministic.
	hexID := saltedHex(id)
	want := filepath.Join(dir, "p"+hexID[:16]+".sock")
	if got != want {
		t.Fatalf("endpointIn(long id) = %q, want %q", got, want)
	}
	if !fits(got) {
		t.Fatalf("fallback endpoint %q is %d bytes, want it under the cap", got, len(got))
	}
	if strings.Contains(filepath.Base(got), "x") {
		t.Fatalf("fallback %q leaks the raw id", got)
	}
	// Salt-scoped: the unsalted hash another extension would derive from
	// the same id must NOT be our name.
	unsalted := sha256.Sum256([]byte(id))
	if name := filepath.Base(got); strings.Contains(name, hex.EncodeToString(unsalted[:])[:16]) {
		t.Fatalf("fallback %q contains the unsalted hash", name)
	}
	if again := endpointIn(dir, id); again != got {
		t.Fatalf("derivation is not deterministic: %q vs %q", got, again)
	}
}

// TestEndpointHashedFallbackFitsADeepTempDir: a macOS-shaped deep
// $TMPDIR (49 bytes) plus a uuid overflows the readable name; the hashed
// fallback must still fit under the same cap both ends enforce.
func TestEndpointHashedFallbackFitsADeepTempDir(t *testing.T) {
	// Build the deep dir exactly as the Rust test does rather than
	// hand-counting a literal.
	base := string(filepath.Separator) + "var" + string(filepath.Separator) + "folders" + string(filepath.Separator) + "xx" + string(filepath.Separator)
	dir := base + strings.Repeat("y", 49-len(base)-1) + "T"
	if len(dir) != 49 {
		t.Fatalf("deep dir is %d bytes, want 49 (macOS $TMPDIR shape)", len(dir))
	}
	id := "018f2c3d-4e5b-7a8b-9c0d-1e2f3a4b5c6d" // uuidv7, 36 chars
	readable := filepath.Join(dir, "pig-sandbox-"+id+".sock")
	if fits(readable) {
		t.Fatalf("test setup: readable %q fits, want it to overflow", readable)
	}
	got := endpointIn(dir, id)
	if !fits(got) {
		t.Fatalf("endpoint %q is %d bytes, want it under the cap", got, len(got))
	}
	name := filepath.Base(got)
	if !strings.HasPrefix(name, "p") || !strings.HasSuffix(name, ".sock") {
		t.Fatalf("fallback name = %q, want p<hash>.sock", name)
	}
	if want := "p" + saltedHex(id)[:16] + ".sock"; name != want {
		t.Fatalf("fallback name = %q, want %q", name, want)
	}
}

// TestEndpointShrinksToFitTheTempDir: when the full fallback name
// (`p`+16 hex+`.sock`) does not fit, the hash shrinks char by char —
// without the suffix, never below the 8-char minimum — instead of losing
// the link.
func TestEndpointShrinksToFitTheTempDir(t *testing.T) {
	id := "018f2c3d-4e5b-7a8b-9c0d-1e2f3a4b5c6d"
	hexID := saltedHex(id)
	// 85 bytes of dir: the readable name (139) and the full fallback
	// (108) both overflow, `p`+15 hex (102) overflows, and `p`+12 hex
	// (99) is the first form under the cap.
	dir := strings.Repeat("d", 85)
	got := endpointIn(dir, id)
	want := filepath.Join(dir, "p"+hexID[:12])
	if got != want {
		t.Fatalf("endpointIn(tight dir) = %q, want %q", got, want)
	}
	if !fits(got) {
		t.Fatalf("shrunk endpoint %q is %d bytes, want it under the cap", got, len(got))
	}
	if name := filepath.Base(got); !strings.HasPrefix(name, "p") || strings.Contains(name, ".sock") {
		t.Fatalf("shrunk name = %q, want a bare p<hash> with no suffix", name)
	}
}

// TestEndpointRefusedWhenEvenTheHashOverflows: below the minimum hashed
// name the endpoint stays over the cap — both ends derive the same
// over-long name and refuse it identically (no link, never two ends
// meeting at different paths).
func TestEndpointRefusedWhenEvenTheHashOverflows(t *testing.T) {
	id := "sess-1"
	dir := strings.Repeat("d", maxEndpointBytes)
	got := endpointIn(dir, id)
	if fits(got) {
		t.Fatalf("endpoint %q fits, want it over the cap so both ends refuse it", got)
	}
	want := filepath.Join(dir, "p"+saltedHex(id)[:minHashedHex])
	if got != want {
		t.Fatalf("endpointIn(absurd dir) = %q, want %q", got, want)
	}
	if again := endpointIn(dir, id); again != got {
		t.Fatalf("refusal is not deterministic: %q vs %q", got, again)
	}
}
