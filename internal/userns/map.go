// Package userns builds, formats and verifies subordinate UID/GID mappings for
// rootless containers. It has no build constraints so the validation and
// mapping logic can be unit-tested on any host; the kernel operations that
// apply a mapping live in internal/container.
package userns

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// MaxID is the largest valid 32-bit UID/GID. The value 4294967295
// (0xFFFFFFFF) is the invalid "no owner" sentinel and is not allowed.
const MaxID = uint64(1)<<32 - 2

// MaxExtents matches the Linux kernel limit for uid_map/gid_map entries
// (UID_GID_MAP_MAX_EXTENTS). Newer kernels support this many; older kernels
// may accept fewer and fail closed when the map is written.
const MaxExtents = 340

// Range is one host subordinate ID range from /etc/subuid or /etc/subgid.
type Range struct {
	Start  uint64
	Length uint64
}

// Mapping is one uid_map/gid_map line: Length IDs starting at ContainerStart
// inside the namespace map to host IDs starting at HostStart.
type Mapping struct {
	ContainerStart uint64
	HostStart      uint64
	Length         uint64
}

// Plan is the complete ID translation for one rootless container.
type Plan struct {
	UID []Mapping
	GID []Mapping
}

// Identity is the invoking unprivileged host user.
type Identity struct {
	Username string
	UID      uint32
	GID      uint32
}

func parseDecimal(s, what string) (uint64, error) {
	if s == "" {
		return 0, fmt.Errorf("%s is empty", what)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("invalid %s %q: expected a decimal number", what, s)
		}
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w", what, s, err)
	}
	return v, nil
}

func validateRange(start, length uint64, what string) error {
	if length == 0 {
		return fmt.Errorf("%s has zero length", what)
	}
	if start == 0 {
		return fmt.Errorf("%s starts at host ID 0, which is not allowed", what)
	}
	if start > MaxID || length > MaxID {
		return fmt.Errorf("%s %d+%d exceeds the 32-bit ID space", what, start, length)
	}
	// start <= MaxID and length <= MaxID, so MaxID+1-start cannot underflow.
	if length > MaxID+1-start {
		return fmt.Errorf("%s %d+%d exceeds the 32-bit ID space", what, start, length)
	}
	return nil
}

func validateMapping(m Mapping, what string) error {
	if m.Length == 0 {
		return fmt.Errorf("%s mapping has zero length", what)
	}
	if m.HostStart == 0 {
		return fmt.Errorf("%s mapping starts at host ID 0, which is not allowed", what)
	}
	if m.ContainerStart > MaxID || m.HostStart > MaxID || m.Length > MaxID {
		return fmt.Errorf("%s mapping %d %d %d exceeds the 32-bit ID space", what, m.ContainerStart, m.HostStart, m.Length)
	}
	if m.Length > MaxID+1-m.ContainerStart || m.Length > MaxID+1-m.HostStart {
		return fmt.Errorf("%s mapping %d %d %d exceeds the 32-bit ID space", what, m.ContainerStart, m.HostStart, m.Length)
	}
	return nil
}

// ParseSubID parses subordinate ID records for one user. Lines must have the
// form name:start:count. Blank lines and lines starting with "#" are ignored.
// All non-comment records are validated; malformed records fail instead of
// being silently skipped. Records match either the username or the numeric
// UID. Returned ranges keep file order.
func ParseSubID(data []byte, username string, uid uint32) ([]Range, error) {
	uidText := strconv.FormatUint(uint64(uid), 10)
	var out []Range
	lines := strings.Split(string(data), "\n")
	for i, raw := range lines {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) != 3 {
			return nil, fmt.Errorf("line %d: expected name:start:count, got %q", i+1, line)
		}
		name := strings.TrimSpace(parts[0])
		if name == "" {
			return nil, fmt.Errorf("line %d: empty subordinate ID owner", i+1)
		}
		start, err := parseDecimal(strings.TrimSpace(parts[1]), "start")
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		length, err := parseDecimal(strings.TrimSpace(parts[2]), "count")
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		if err := validateRange(start, length, "subordinate range"); err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		matched := name == uidText || (username != "" && name == username)
		if matched {
			out = append(out, Range{Start: start, Length: length})
		}
	}
	return out, nil
}

func buildIDMappings(own uint64, ranges []Range, kind string) ([]Mapping, error) {
	if own == 0 {
		return nil, fmt.Errorf("rootless mapping requires a non-root invoking %s", kind)
	}
	if len(ranges) == 0 {
		return nil, fmt.Errorf("no subordinate %s ranges configured", kind)
	}
	if 1+len(ranges) > MaxExtents {
		return nil, fmt.Errorf("too many subordinate %s ranges: %d (kernel allows at most %d mapping entries)", kind, len(ranges), MaxExtents-1)
	}

	sorted := append([]Range(nil), ranges...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Start == sorted[j].Start {
			return sorted[i].Length < sorted[j].Length
		}
		return sorted[i].Start < sorted[j].Start
	})

	hasPrev := false
	var prev Range
	for _, r := range sorted {
		if err := validateRange(r.Start, r.Length, "subordinate "+kind+" range"); err != nil {
			return nil, err
		}
		end := r.Start + r.Length
		if hasPrev {
			prevEnd := prev.Start + prev.Length
			if r.Start < prevEnd {
				return nil, fmt.Errorf("duplicate or overlapping subordinate %s ranges: %d+%d and %d+%d", kind, prev.Start, prev.Length, r.Start, r.Length)
			}
		}
		if own >= r.Start && own < end {
			return nil, fmt.Errorf("subordinate %s range %d+%d includes the invoking host %s %d", kind, r.Start, r.Length, kind, own)
		}
		prev = r
		hasPrev = true
	}

	mappings := []Mapping{{ContainerStart: 0, HostStart: own, Length: 1}}
	next := uint64(1)
	for _, r := range sorted {
		if next > MaxID || r.Length > MaxID+1-next {
			return nil, fmt.Errorf("container %s mapping exceeds the 32-bit ID space", kind)
		}
		mappings = append(mappings, Mapping{ContainerStart: next, HostStart: r.Start, Length: r.Length})
		next += r.Length
	}
	return mappings, nil
}

// BuildPlan converts subordinate ranges into the rootless mapping model:
// container ID 0 maps to the invoking host ID, and container IDs starting at 1
// map to the configured subordinate ranges in ascending host-start order. It
// rejects empty, overlapping, out-of-range or root-including ranges, and
// mismatched UID/GID mapping sizes.
func BuildPlan(identity Identity, subuid, subgid []Range) (Plan, error) {
	if identity.UID == 0 || identity.GID == 0 {
		return Plan{}, fmt.Errorf("rootless mapping requires a non-root invoking UID and GID (got %d:%d)", identity.UID, identity.GID)
	}
	uidMaps, err := buildIDMappings(uint64(identity.UID), subuid, "UID")
	if err != nil {
		return Plan{}, err
	}
	gidMaps, err := buildIDMappings(uint64(identity.GID), subgid, "GID")
	if err != nil {
		return Plan{}, err
	}
	if countIDs(uidMaps) != countIDs(gidMaps) {
		return Plan{}, fmt.Errorf("subordinate UID and GID mapping sizes differ (%d UID IDs, %d GID IDs)", countIDs(uidMaps), countIDs(gidMaps))
	}
	return Plan{UID: uidMaps, GID: gidMaps}, nil
}

func countIDs(maps []Mapping) uint64 {
	var total uint64
	for _, m := range maps {
		total += m.Length
	}
	return total
}

// Format renders mappings in the kernel uid_map/gid_map text format.
func Format(maps []Mapping) string {
	var sb strings.Builder
	for _, m := range maps {
		fmt.Fprintf(&sb, "%d %d %d\n", m.ContainerStart, m.HostStart, m.Length)
	}
	return sb.String()
}

// HelperArgs returns the argv tail for newuidmap/newgidmap:
// <pid> <inside> <outside> <count> [<inside> <outside> <count>...].
func HelperArgs(pid int, maps []Mapping) []string {
	args := make([]string, 0, 1+3*len(maps))
	args = append(args, strconv.Itoa(pid))
	for _, m := range maps {
		args = append(args,
			strconv.FormatUint(m.ContainerStart, 10),
			strconv.FormatUint(m.HostStart, 10),
			strconv.FormatUint(m.Length, 10),
		)
	}
	return args
}

// Parse reads a kernel uid_map/gid_map file. Each non-empty line must contain
// three decimal numbers and the resulting mapping must be non-overlapping.
func Parse(data []byte) ([]Mapping, error) {
	var out []Mapping
	lines := strings.Split(string(data), "\n")
	for i, raw := range lines {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return nil, fmt.Errorf("line %d: expected \"inside outside count\", got %q", i+1, line)
		}
		var values [3]uint64
		for j, field := range fields {
			v, err := parseDecimal(field, "mapping field")
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", i+1, err)
			}
			values[j] = v
		}
		m := Mapping{ContainerStart: values[0], HostStart: values[1], Length: values[2]}
		if err := validateMapping(m, "read-back"); err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		out = append(out, m)
	}
	if err := checkNoOverlap(out, "container"); err != nil {
		return nil, err
	}
	if err := checkNoOverlap(out, "host"); err != nil {
		return nil, err
	}
	return out, nil
}

func checkNoOverlap(maps []Mapping, side string) error {
	sorted := append([]Mapping(nil), maps...)
	if side == "container" {
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].ContainerStart < sorted[j].ContainerStart })
		for i := 1; i < len(sorted); i++ {
			if sorted[i].ContainerStart < sorted[i-1].ContainerStart+sorted[i-1].Length {
				return fmt.Errorf("overlapping container ID mappings in read-back")
			}
		}
		return nil
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].HostStart < sorted[j].HostStart })
	for i := 1; i < len(sorted); i++ {
		if sorted[i].HostStart < sorted[i-1].HostStart+sorted[i-1].Length {
			return fmt.Errorf("overlapping host ID mappings in read-back")
		}
	}
	return nil
}

// Verify compares an expected mapping with the kernel read-back. Order of
// extents does not matter; every extent must match exactly.
func Verify(expected, actual []Mapping) error {
	if len(expected) != len(actual) {
		return fmt.Errorf("mapping entry count mismatch: expected %d, got %d", len(expected), len(actual))
	}
	exp := append([]Mapping(nil), expected...)
	got := append([]Mapping(nil), actual...)
	sort.Slice(exp, func(i, j int) bool { return exp[i].ContainerStart < exp[j].ContainerStart })
	sort.Slice(got, func(i, j int) bool { return got[i].ContainerStart < got[j].ContainerStart })
	for i := range exp {
		if exp[i] != got[i] {
			return fmt.Errorf("mapping mismatch: expected %d %d %d, got %d %d %d",
				exp[i].ContainerStart, exp[i].HostStart, exp[i].Length,
				got[i].ContainerStart, got[i].HostStart, got[i].Length)
		}
	}
	return nil
}
