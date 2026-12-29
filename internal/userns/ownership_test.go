package userns

import (
	"strings"
	"testing"
)

func testOwnershipPlan() Plan {
	return Plan{
		UID: []Mapping{{ContainerStart: 0, HostStart: 1000, Length: 1}, {ContainerStart: 1, HostStart: 100000, Length: 100}},
		GID: []Mapping{{ContainerStart: 0, HostStart: 1000, Length: 1}, {ContainerStart: 1, HostStart: 200000, Length: 100}},
	}
}

func TestContainerHostTranslationRoundTrip(t *testing.T) {
	plan := testOwnershipPlan()
	cases := []struct {
		container uint64
		uid, gid  uint64
	}{
		{0, 1000, 1000},
		{1, 100000, 200000},
		{42, 100041, 200041},
		{100, 100099, 200099},
	}
	for _, tc := range cases {
		gotUID, ok := ContainerToHost(plan.UID, tc.container)
		if !ok || gotUID != tc.uid {
			t.Fatalf("ContainerToHost UID(%d) = %d,%v want %d,true", tc.container, gotUID, ok, tc.uid)
		}
		gotGID, ok := ContainerToHost(plan.GID, tc.container)
		if !ok || gotGID != tc.gid {
			t.Fatalf("ContainerToHost GID(%d) = %d,%v want %d,true", tc.container, gotGID, ok, tc.gid)
		}
		backUID, ok := HostToContainer(plan.UID, tc.uid)
		if !ok || backUID != tc.container {
			t.Fatalf("HostToContainer UID(%d) = %d,%v want %d,true", tc.uid, backUID, ok, tc.container)
		}
		backGID, ok := HostToContainer(plan.GID, tc.gid)
		if !ok || backGID != tc.container {
			t.Fatalf("HostToContainer GID(%d) = %d,%v want %d,true", tc.gid, backGID, ok, tc.container)
		}
	}
	if _, ok := ContainerToHost(plan.UID, 101); ok {
		t.Fatal("container ID above mapped range unexpectedly mapped")
	}
	if _, ok := HostToContainer(plan.UID, 100100); ok {
		t.Fatal("host ID outside subordinate range unexpectedly mapped")
	}
	if _, ok := ContainerToHost(plan.UID, 1000); ok {
		t.Fatal("container ID 1000 must not be mistaken for host ID")
	}
}

func TestMultipleExtentsTranslateBothDirections(t *testing.T) {
	plan := BuildTestPlan()
	host, ok := ContainerToHost(plan.UID, 5001)
	if !ok || host != 300000 {
		t.Fatalf("mapped ID 5001 = %d,%v want 300000,true", host, ok)
	}
	back, ok := HostToContainer(plan.UID, 300000)
	if !ok || back != 5001 {
		t.Fatalf("host ID 300000 = %d,%v want 5001,true", back, ok)
	}
}

func BuildTestPlan() Plan {
	return Plan{
		UID: []Mapping{{0, 1000, 1}, {1, 100000, 5000}, {5001, 300000, 3000}},
		GID: []Mapping{{0, 1001, 1}, {1, 200000, 5000}, {5001, 400000, 3000}},
	}
}

func TestValidateContainerIDsRefusesSingleIDMapForNonRoot(t *testing.T) {
	single := Plan{
		UID: []Mapping{{0, 1000, 1}},
		GID: []Mapping{{0, 1000, 1}},
	}
	if err := ValidateContainerIDs(single, 0, 0); err != nil {
		t.Fatalf("mapping 0:0 must be allowed: %v", err)
	}
	err := ValidateContainerIDs(single, 1000, 1000)
	if err == nil || !strings.Contains(err.Error(), "single-ID") || !strings.Contains(err.Error(), "subordinate") {
		t.Fatalf("single-ID map error = %v, want explicit subordinate-ID refusal", err)
	}
	err = ValidateContainerIDs(single, 1000, 0)
	if err == nil || !strings.Contains(err.Error(), "UID 1000") {
		t.Fatalf("non-root UID with root GID error = %v", err)
	}
	err = ValidateContainerIDs(single, 0, 1000)
	if err == nil || !strings.Contains(err.Error(), "GID 1000") {
		t.Fatalf("non-root GID error = %v", err)
	}
}

func TestValidateContainerIDsRejectsUnmappedSpecificID(t *testing.T) {
	plan := testOwnershipPlan()
	if err := ValidateContainerIDs(plan, 100, 100); err != nil {
		t.Fatalf("mapped max ID rejected: %v", err)
	}
	err := ValidateContainerIDs(plan, 101, 0)
	if err == nil || !strings.Contains(err.Error(), "UID 101") || !strings.Contains(err.Error(), "not covered") {
		t.Fatalf("unmapped UID error = %v", err)
	}
	err = ValidateContainerIDs(plan, 0, 101)
	if err == nil || !strings.Contains(err.Error(), "GID 101") {
		t.Fatalf("unmapped GID error = %v", err)
	}
}

func TestArchiveOwnershipToContainer(t *testing.T) {
	plan := testOwnershipPlan()
	uid, gid, err := ArchiveOwnershipToContainer(plan, 100042, 200042)
	if err != nil {
		t.Fatalf("ArchiveOwnershipToContainer: %v", err)
	}
	if uid != 43 || gid != 43 {
		t.Fatalf("translated = %d:%d, want 43:43", uid, gid)
	}
	uid, gid, err = ArchiveOwnershipToContainer(plan, 1000, 1000)
	if err != nil || uid != 0 || gid != 0 {
		t.Fatalf("host euid ownership = %d:%d,%v want 0:0", uid, gid, err)
	}
	if _, _, err := ArchiveOwnershipToContainer(plan, 0, 1000); err == nil || !strings.Contains(err.Error(), "host UID 0") {
		t.Fatalf("host root ownership error = %v, want unmapped host UID failure", err)
	}
	if _, _, err := ArchiveOwnershipToContainer(plan, 1000, 999999); err == nil || !strings.Contains(err.Error(), "host GID 999999") {
		t.Fatalf("unmapped host GID error = %v", err)
	}
}
