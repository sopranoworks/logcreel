package store

import (
	"strings"
	"testing"
	"time"

	"github.com/sopranoworks/logcreel/internal/config"
)

// §4.3: debug.FreeOSMemory is called when one global-limit removal freed
// at least 1 MiB and at least a quarter of what was held, and not for a
// smaller removal.
func TestFreeOSMemoryAfterGlobalLimitRemoval(t *testing.T) {
	s, c := newTest(func(cfg *config.Config) { cfg.Storage.GlobalLimitBytes = 4 << 20 })
	calls := make(chan struct{}, 16)
	s.freeOSMemory = func() { calls <- struct{}{} }
	called := func(within time.Duration) bool {
		select {
		case <-calls:
			return true
		case <-time.After(within):
			return false
		}
	}
	conn := s.OpenConn("test")
	// An entry's size is its text plus its headline (§4.2), and a
	// one-line message is in both: half a MiB of message is an entry of
	// a little over 1 MiB.
	mib := strings.Repeat("x", 1<<19)

	for i := 0; i < 3; i++ {
		conn.Receive([]byte(line("old", "n", "INFO", mib)))
	}
	if called(200 * time.Millisecond) {
		t.Fatal("FreeOSMemory called while under global_limit_bytes")
	}
	held := s.TotalBytes()

	// A fourth entry of a little over 1 MiB passes the limit: the oldest
	// entry of the least recently updated project goes. That frees over
	// 1 MiB, more than a quarter of what was held.
	c.advance(time.Second)
	conn.Receive([]byte(line("new", "n", "INFO", mib)))
	if got := s.TotalBytes(); got > 4<<20 || got >= held+1<<20 {
		t.Fatalf("after the removal %d bytes are held (before the line: %d)", got, held)
	}
	if got := logs(t, s, "old"); got != "2 3" {
		t.Errorf("project old holds %q, want 2 3", got)
	}
	if !called(5 * time.Second) {
		t.Error("FreeOSMemory not called after a large global-limit removal")
	}
	if called(200 * time.Millisecond) {
		t.Error("FreeOSMemory called more than once for one removal")
	}

	// A removal of less than 1 MiB does not call it.
	s, c = newTest(func(cfg *config.Config) { cfg.Storage.GlobalLimitBytes = 4 << 20 })
	s.freeOSMemory = func() { calls <- struct{}{} }
	conn = s.OpenConn("test")
	part := strings.Repeat("x", 100<<10) // an entry of about 200 KiB
	for s.TotalBytes()+2*int64(len(part)) < 4<<20 {
		conn.Receive([]byte(line("old", "n", "INFO", part)))
	}
	c.advance(time.Second)
	conn.Receive([]byte(line("new", "n", "INFO", part)))
	conn.Receive([]byte(line("new", "n", "INFO", part)))
	if got := s.TotalBytes(); got > 4<<20 {
		t.Fatalf("%d bytes held, over global_limit_bytes", got)
	}
	if got := logs(t, s, "old"); strings.HasPrefix(got, "1 ") {
		t.Fatalf("the global limit removed nothing from project old: %q", got)
	}
	if called(300 * time.Millisecond) {
		t.Error("FreeOSMemory called after a global-limit removal of less than 1 MiB")
	}
}
