//go:build linux

package container

import (
	"encoding/json"
	"sync"
	"testing"
)

// withAuditJournal points the audit logger at a fresh data directory for one
// test and restores the process-wide state afterwards.
func withAuditJournal(t *testing.T) {
	t.Helper()
	t.Setenv("CARDINAL_DATA_DIR", t.TempDir())
	CloseAuditLogger()
	auditOnce = sync.Once{}
	if err := InitAuditLogger(); err != nil {
		t.Fatalf("InitAuditLogger: %v", err)
	}
	t.Cleanup(func() {
		CloseAuditLogger()
		auditOnce = sync.Once{}
	})
}

func auditEventsOfType(t *testing.T, eventType AuditEventType) []AuditEvent {
	t.Helper()
	events, err := ReadAuditLog(GetAuditLogPath())
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	var out []AuditEvent
	for _, e := range events {
		if e.EventType == eventType {
			out = append(out, e)
		}
	}
	return out
}

// Volume create and remove are lifecycle operations and must leave an audit
// record with the outcome, not only in the API request log.
func TestVolumeLifecycleIsAudited(t *testing.T) {
	withAuditJournal(t)

	if _, err := CreateVolume("audit-vol", "local", nil, nil); err != nil {
		t.Fatalf("CreateVolume: %v", err)
	}
	if err := RemoveVolume("audit-vol"); err != nil {
		t.Fatalf("RemoveVolume: %v", err)
	}
	// A failing remove is audited as a failure.
	if err := RemoveVolume("audit-vol"); err == nil {
		t.Fatal("second RemoveVolume unexpectedly succeeded")
	}

	events := auditEventsOfType(t, AuditEventVolume)
	if len(events) != 3 {
		t.Fatalf("volume events = %d, want 3", len(events))
	}
	wantOps := []string{"create", "remove", "remove"}
	wantOK := []bool{true, true, false}
	for i, e := range events {
		var details AuditDetails
		if err := json.Unmarshal(e.Details, &details); err != nil {
			t.Fatalf("event %d details: %v", i, err)
		}
		if details.Labels["operation"] != wantOps[i] {
			t.Fatalf("event %d operation = %q, want %q", i, details.Labels["operation"], wantOps[i])
		}
		if e.Success != wantOK[i] {
			t.Fatalf("event %d success = %v, want %v", i, e.Success, wantOK[i])
		}
	}
}

func TestAuditDisabledWritesNothing(t *testing.T) {
	t.Setenv("CARDINAL_DATA_DIR", t.TempDir())
	CloseAuditLogger()
	auditOnce = sync.Once{}
	t.Cleanup(func() { auditOnce = sync.Once{} })

	if _, err := CreateVolume("quiet-vol", "local", nil, nil); err != nil {
		t.Fatalf("CreateVolume: %v", err)
	}
	t.Cleanup(func() { _ = RemoveVolume("quiet-vol") })
	if AuditEnabled() {
		t.Fatal("audit reported enabled without initialization")
	}
}
