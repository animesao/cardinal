package userns

import "fmt"

// ContainerToHost translates a container ID to its host ID using the supplied
// mapping extents. The bool is false when the ID is outside all mapped ranges.
func ContainerToHost(maps []Mapping, containerID uint64) (uint64, bool) {
	if containerID > MaxID {
		return 0, false
	}
	for _, m := range maps {
		if m.Length == 0 || containerID < m.ContainerStart {
			continue
		}
		offset := containerID - m.ContainerStart
		if offset >= m.Length {
			continue
		}
		if m.HostStart > MaxID || offset > MaxID-m.HostStart {
			return 0, false
		}
		return m.HostStart + offset, true
	}
	return 0, false
}

// HostToContainer translates a host ID back to its container ID using the
// supplied mapping extents. The bool is false when the host ID is not mapped.
func HostToContainer(maps []Mapping, hostID uint64) (uint64, bool) {
	if hostID > MaxID {
		return 0, false
	}
	for _, m := range maps {
		if m.Length == 0 || hostID < m.HostStart {
			continue
		}
		offset := hostID - m.HostStart
		if offset >= m.Length {
			continue
		}
		if m.ContainerStart > MaxID || offset > MaxID-m.ContainerStart {
			return 0, false
		}
		return m.ContainerStart + offset, true
	}
	return 0, false
}

// HasSubordinateIDs reports whether the map contains at least one container ID
// above 0. A single-ID map maps only container 0.
func HasSubordinateIDs(maps []Mapping) bool {
	for _, m := range maps {
		if m.Length > 0 && (m.ContainerStart > 0 || m.Length > 1) {
			return true
		}
	}
	return false
}

// RequireContainerToHost translates a container ID or returns an actionable
// error that names the kind (UID or GID).
func RequireContainerToHost(maps []Mapping, containerID uint64, kind string) (uint64, error) {
	hostID, ok := ContainerToHost(maps, containerID)
	if ok {
		return hostID, nil
	}
	if containerID > MaxID {
		return 0, fmt.Errorf("container %s %d is outside the 32-bit ID space", kind, containerID)
	}
	if containerID > 0 && !HasSubordinateIDs(maps) {
		return 0, fmt.Errorf("single-ID %s map is refused for non-root container %s %d: configure a subordinate %s range and newuidmap/newgidmap", kind, kind, containerID, kind)
	}
	return 0, fmt.Errorf("container %s %d is not covered by the rootless %s mapping; configure a larger subordinate %s range", kind, containerID, kind, kind)
}

// RequireHostToContainer translates a host ID back to a container ID or
// returns an actionable mapping error.
func RequireHostToContainer(maps []Mapping, hostID uint64, kind string) (uint64, error) {
	containerID, ok := HostToContainer(maps, hostID)
	if ok {
		return containerID, nil
	}
	if hostID > MaxID {
		return 0, fmt.Errorf("host %s %d is outside the 32-bit ID space", kind, hostID)
	}
	return 0, fmt.Errorf("host %s %d is not covered by the rootless %s mapping; cannot translate ownership without a matching subordinate %s range", kind, hostID, kind, kind)
}

// ValidateContainerIDs verifies that both container IDs are mapped. A non-root
// ID with only a single-ID map is refused with an explicit error instead of
// falling back to an unmapped setuid/chown.
func ValidateContainerIDs(plan Plan, uid, gid uint64) error {
	if _, err := RequireContainerToHost(plan.UID, uid, "UID"); err != nil {
		return err
	}
	if _, err := RequireContainerToHost(plan.GID, gid, "GID"); err != nil {
		return err
	}
	return nil
}

// ValidateContainerUser is an alias for ValidateContainerIDs with wording
// used when validating an image or --user container identity.
func ValidateContainerUser(plan Plan, uid, gid uint64) error {
	return ValidateContainerIDs(plan, uid, gid)
}

// ArchiveOwnershipToContainer converts host numeric ownership (for example
// from stat(2) of host storage) into container-relative IDs for a backup tar
// header. Unmapped host IDs fail instead of silently writing the invoking
// user's host UID into the archive.
func ArchiveOwnershipToContainer(plan Plan, hostUID, hostGID uint64) (uint32, uint32, error) {
	cuid, err := RequireHostToContainer(plan.UID, hostUID, "UID")
	if err != nil {
		return 0, 0, err
	}
	cgid, err := RequireHostToContainer(plan.GID, hostGID, "GID")
	if err != nil {
		return 0, 0, err
	}
	return uint32(cuid), uint32(cgid), nil
}
