//go:build linux

package container

import (
	"fmt"
	"sync"
	"testing"
)

// Concurrent writers must never interleave JSON records: every line in the
// journal has to decode, and every event has to be present exactly once.
func TestAuditLoggerConcurrentWritesStayWellFormed(t *testing.T) {
	withAuditJournal(t)

	const writers = 16
	const perWriter = 50

	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				name := fmt.Sprintf("w%02d-%03d", id, i)
				LogAuditEvent(AuditEventVolume, "", name, true,
					&AuditDetails{Image: name}, nil)
			}
		}(w)
	}
	wg.Wait()

	events, err := ReadAuditLog(GetAuditLogPath())
	if err != nil {
		t.Fatalf("read audit log: %v (a torn record would fail here)", err)
	}
	if len(events) != writers*perWriter {
		t.Fatalf("got %d events, want %d", len(events), writers*perWriter)
	}

	seen := make(map[string]int, len(events))
	for _, e := range events {
		seen[e.ContainerName]++
	}
	for name, n := range seen {
		if n != 1 {
			t.Fatalf("event %s recorded %d times, want 1", name, n)
		}
	}
}
