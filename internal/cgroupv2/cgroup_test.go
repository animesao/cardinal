package cgroupv2

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseProcSelfCgroup(t *testing.T) {
	data := []byte("12:memory:/legacy\n0::/user.slice/user-1000.slice/app.slice/run.scope\n")
	got, err := ParseProcSelfCgroup(data)
	if err != nil {
		t.Fatalf("ParseProcSelfCgroup: %v", err)
	}
	if got != "/user.slice/user-1000.slice/app.slice/run.scope" {
		t.Fatalf("path = %q", got)
	}
	root, err := ParseProcSelfCgroup([]byte("0::/\n"))
	if err != nil || root != "/" {
		t.Fatalf("root path = %q, %v", root, err)
	}
}

func TestParseProcSelfCgroupRejectsBadInput(t *testing.T) {
	cases := []string{
		"",
		"12:memory:/legacy\n",
		"0::relative/path\n",
		"0::/a/../b\n",
		"0::/one\n0::/two\n",
		"not a cgroup line\n",
		"0::/bad\x00path\n",
	}
	for _, input := range cases {
		if _, err := ParseProcSelfCgroup([]byte(input)); err == nil {
			t.Fatalf("expected error for %q", input)
		}
	}
}

func TestJoinMountPath(t *testing.T) {
	rootAbs, err := filepath.Abs("/sys/fs/cgroup")
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	got, err := JoinMountPath("/sys/fs/cgroup", "/user.slice/run.scope")
	if err != nil {
		t.Fatalf("JoinMountPath: %v", err)
	}
	want := filepath.Join(rootAbs, "user.slice", "run.scope")
	if got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	root, err := JoinMountPath("/sys/fs/cgroup", "/")
	if err != nil || root != rootAbs {
		t.Fatalf("root = %q, %v", root, err)
	}
	for _, bad := range []string{"", "relative", "/../etc", "/a/../../etc"} {
		if _, err := JoinMountPath("/sys/fs/cgroup", bad); err == nil {
			t.Fatalf("expected escape/error for %q", bad)
		}
	}
}

func filepathSlash(p string) string {
	return strings.ReplaceAll(p, "\\", "/")
}

func TestSafeChild(t *testing.T) {
	got, err := SafeChild("/sys/fs/cgroup/base/cardinal", "abc123")
	if err != nil {
		t.Fatalf("SafeChild: %v", err)
	}
	if filepathSlash(got) != "/sys/fs/cgroup/base/cardinal/abc123" {
		t.Fatalf("path = %q", got)
	}
	for _, bad := range []string{"", ".", "..", "a/b", "a\\b", "bad\x00id", "a b", "-?x"} {
		if _, err := SafeChild("/sys/fs/cgroup", bad); err == nil {
			t.Fatalf("expected invalid component error for %q", bad)
		}
	}
}

func TestParseListAndMissingControllers(t *testing.T) {
	list := ParseList([]byte("cpu pids memory +io pids -cpu\n"))
	want := []string{"cpu", "pids", "memory", "io"}
	if !reflect.DeepEqual(list, want) {
		t.Fatalf("list = %#v, want %#v", list, want)
	}
	missing := MissingControllers([]string{"pids", "cpu"}, []string{"pids", "memory", "cpu", "memory"})
	if !reflect.DeepEqual(missing, []string{"memory"}) {
		t.Fatalf("missing = %#v", missing)
	}
}

func TestRequiredControllers(t *testing.T) {
	cases := []struct {
		memory int64
		cpu    float64
		want   []string
	}{
		{0, 0, []string{"pids"}},
		{1024, 0, []string{"pids", "memory"}},
		{0, 1.5, []string{"pids", "cpu"}},
		{1024, 1.5, []string{"pids", "memory", "cpu"}},
		{0, 0.5, []string{"pids", "cpu"}},
	}
	for _, tc := range cases {
		if got := RequiredControllers(tc.memory, tc.cpu); !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("RequiredControllers(%d,%v) = %#v, want %#v", tc.memory, tc.cpu, got, tc.want)
		}
	}
}

func TestParseProcs(t *testing.T) {
	procs, err := ParseProcs([]byte("1000\n1001\n"))
	if err != nil {
		t.Fatalf("ParseProcs: %v", err)
	}
	if !reflect.DeepEqual(procs, []int{1000, 1001}) {
		t.Fatalf("procs = %#v", procs)
	}
	empty, err := ParseProcs(nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty = %#v, %v", empty, err)
	}
	for _, bad := range []string{"abc", "0", "-1", "12 x"} {
		if _, err := ParseProcs([]byte(bad)); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
}

func TestPlanControllerEnable(t *testing.T) {
	// Nothing missing: no mutation.
	action, err := PlanControllerEnable([]int{100}, 100, []string{"pids"}, []string{"pids"})
	if err != nil || action.MoveSelf || len(action.Missing) != 0 {
		t.Fatalf("enabled action = %#v, %v", action, err)
	}
	// Empty delegated cgroup: enable directly.
	action, err = PlanControllerEnable(nil, 100, nil, []string{"pids", "memory"})
	if err != nil || action.MoveSelf || !reflect.DeepEqual(action.Missing, []string{"pids", "memory"}) {
		t.Fatalf("empty action = %#v, %v", action, err)
	}
	// Only current process: move self first.
	action, err = PlanControllerEnable([]int{100}, 100, []string{"pids"}, []string{"pids", "cpu"})
	if err != nil || !action.MoveSelf || !reflect.DeepEqual(action.Missing, []string{"cpu"}) {
		t.Fatalf("self action = %#v, %v", action, err)
	}
	// Other processes: fail closed, also when controllers are already enabled.
	for _, procs := range [][]int{{200}, {100, 200}} {
		if _, err := PlanControllerEnable(procs, 100, nil, []string{"pids"}); err == nil {
			t.Fatalf("expected error for other processes %v", procs)
		}
		if _, err := PlanControllerEnable(procs, 100, []string{"pids"}, []string{"pids"}); err == nil {
			t.Fatalf("expected shared-cgroup error with enabled controllers for %v", procs)
		}
	}
	// Duplicate self entries still mean only the current process is present.
	action, err = PlanControllerEnable([]int{100, 100}, 100, nil, []string{"pids"})
	if err != nil || !action.MoveSelf {
		t.Fatalf("duplicate self action = %#v, %v", action, err)
	}
	// Missing required only; already enabled controllers are not requested.
	action, err = PlanControllerEnable(nil, 100, []string{"cpu"}, []string{"cpu", "memory"})
	if err != nil || !reflect.DeepEqual(action.Missing, []string{"memory"}) {
		t.Fatalf("partial action = %#v, %v", action, err)
	}
}
