package bgtasks

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLiveLink is the manual end-to-end probe against a REAL pig-bg-tasks
// session, skipped unless PIG_PWR_LIVE_LINK=1:
//
//	PIG_PWR_LIVE_LINK=1 go test -run TestLiveLink -v ./internal/bgtasks
//
// It subscribes to every live link socket in the OS temp dir, prints the
// ack of each, and then reports every task-busy flip for 25 seconds — so
// starting a background task in that window shows `busy=true`, and its
// completion `busy=false`. A session without pig-bg-tasks simply finds no
// socket and reports that: the same detection the extension performs.
// Both endpoint forms are probed: the readable `pig-sandbox-*.sock` and
// the plugin's salted-hash fallback `p<16 hex>.sock` (an over-long
// readable name gets no socket of that shape at all).
func TestLiveLink(t *testing.T) {
	if os.Getenv("PIG_PWR_LIVE_LINK") != "1" {
		t.Skip("set PIG_PWR_LIVE_LINK=1 to probe a real pig-bg-tasks session")
	}
	patterns := []string{
		filepath.Join(os.TempDir(), "pig-sandbox-*.sock"),
		filepath.Join(os.TempDir(), "p[0-9a-f]*.sock"),
	}
	seen := map[string]bool{}
	var paths []string
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatalf("glob %s: %v", pattern, err)
		}
		for _, p := range matches {
			if !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	live := 0
	for _, path := range paths {
		if strings.Contains(filepath.Base(path), "-asks-") {
			continue // the ask-relay sockets, not this protocol
		}
		watch, err := Subscribe(path, Options{
			DialWindow:   600 * time.Millisecond,
			DialInterval: 100 * time.Millisecond,
		})
		if err != nil {
			t.Logf("skip %s: %v", filepath.Base(path), err)
			continue
		}
		live++
		name := filepath.Base(path)
		fmt.Printf("SUBSCRIBED %s busy=%v\n", name, watch.Busy)
		go func() {
			defer watch.Close()
			deadline := time.Now().Add(25 * time.Second)
			for time.Now().Before(deadline) {
				busy, ok := watch.Next()
				if !ok {
					fmt.Printf("CLOSED %s\n", name)
					return
				}
				fmt.Printf("EVENT %s busy=%v\n", name, busy)
			}
			fmt.Printf("TIMEOUT %s\n", name)
		}()
	}
	if live == 0 {
		t.Fatal("no live pig-bg-tasks link socket found")
	}
	time.Sleep(30 * time.Second)
}
