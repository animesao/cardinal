package userns

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseSubIDMatchesUsernameAndNumericUID(t *testing.T) {
	data := []byte("# comment\nalice:100000:65536\n1000:200000:1000\nbob:300000:1000\n\nalice:400000:10\n")
	ranges, err := ParseSubID(data, "alice", 1000)
	if err != nil {
		t.Fatalf("ParseSubID: %v", err)
	}
	want := []Range{{100000, 65536}, {200000, 1000}, {400000, 10}}
	if !reflect.DeepEqual(ranges, want) {
		t.Fatalf("ranges = %#v, want %#v", ranges, want)
	}
}

func TestParseSubIDNumericOnlyWhenUsernameMissing(t *testing.T) {
	ranges, err := ParseSubID([]byte("1000:100000:100\n"), "", 1000)
	if err != nil {
		t.Fatalf("ParseSubID: %v", err)
	}
	if len(ranges) != 1 || ranges[0] != (Range{100000, 100}) {
		t.Fatalf("unexpected ranges: %#v", ranges)
	}
}

func TestParseSubIDEmptyFile(t *testing.T) {
	ranges, err := ParseSubID([]byte(""), "alice", 1000)
	if err != nil {
		t.Fatalf("empty file should parse: %v", err)
	}
	if len(ranges) != 0 {
		t.Fatalf("expected no ranges, got %#v", ranges)
	}
}

func TestParseSubIDMalformedRecords(t *testing.T) {
	cases := map[string]string{
		"missing field":     "alice:100000\n",
		"extra field":       "alice:100000:10:extra\n",
		"empty owner":       ":100000:10\n",
		"non-numeric start": "alice:abc:10\n",
		"negative start":    "alice:-1:10\n",
		"negative count":    "alice:100000:-10\n",
		"plus sign":         "alice:+100000:10\n",
		"zero length":       "alice:100000:0\n",
		"host zero start":   "alice:0:10\n",
		"start overflow":    "alice:4294967296:1\n",
		"range overflow":    "alice:4294967000:1000\n",
		"uint64 overflow":   "alice:184467440737095516160:1\n",
		"length overflow":   "alice:1:18446744073709551616\n",
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseSubID([]byte(data), "alice", 1000); err == nil {
				t.Fatalf("expected error for %q, got none", data)
			}
		})
	}
}

func TestBuildPlanModel(t *testing.T) {
	plan, err := BuildPlan(
		Identity{Username: "alice", UID: 1000, GID: 1000},
		[]Range{{100000, 65536}},
		[]Range{{100000, 65536}},
	)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	wantUID := []Mapping{{0, 1000, 1}, {1, 100000, 65536}}
	if !reflect.DeepEqual(plan.UID, wantUID) {
		t.Fatalf("UID = %#v, want %#v", plan.UID, wantUID)
	}
	if !reflect.DeepEqual(plan.GID, wantUID) {
		t.Fatalf("GID = %#v, want %#v", plan.GID, wantUID)
	}
	if got := Format(plan.UID); got != "0 1000 1\n1 100000 65536\n" {
		t.Fatalf("Format = %q", got)
	}
	wantArgs := []string{"123", "0", "1000", "1", "1", "100000", "65536"}
	if got := HelperArgs(123, plan.UID); !reflect.DeepEqual(got, wantArgs) {
		t.Fatalf("HelperArgs = %#v, want %#v", got, wantArgs)
	}
}

func TestBuildPlanMultipleRangesDeterministic(t *testing.T) {
	identity := Identity{UID: 1000, GID: 1001}
	subuid := []Range{{300000, 3000}, {100000, 5000}}
	subgid := []Range{{400000, 3000}, {200000, 5000}}
	plan, err := BuildPlan(identity, subuid, subgid)
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}
	wantUID := []Mapping{{0, 1000, 1}, {1, 100000, 5000}, {5001, 300000, 3000}}
	if !reflect.DeepEqual(plan.UID, wantUID) {
		t.Fatalf("UID = %#v, want %#v", plan.UID, wantUID)
	}
	wantGID := []Mapping{{0, 1001, 1}, {1, 200000, 5000}, {5001, 400000, 3000}}
	if !reflect.DeepEqual(plan.GID, wantGID) {
		t.Fatalf("GID = %#v, want %#v", plan.GID, wantGID)
	}
	again, err := BuildPlan(identity, subuid, subgid)
	if err != nil {
		t.Fatalf("BuildPlan repeat: %v", err)
	}
	if !reflect.DeepEqual(plan, again) {
		t.Fatalf("BuildPlan is not deterministic: %#v vs %#v", plan, again)
	}
}

func TestBuildPlanRejectsInvalidConfiguration(t *testing.T) {
	base := Identity{UID: 1000, GID: 1000}
	cases := []struct {
		name   string
		ident  Identity
		subuid []Range
		subgid []Range
	}{
		{"root identity", Identity{UID: 0, GID: 1000}, []Range{{100000, 10}}, []Range{{100000, 10}}},
		{"root gid", Identity{UID: 1000, GID: 0}, []Range{{100000, 10}}, []Range{{100000, 10}}},
		{"no subuid", base, nil, []Range{{100000, 10}}},
		{"no subgid", base, []Range{{100000, 10}}, nil},
		{"zero length", base, []Range{{100000, 0}}, []Range{{100000, 10}}},
		{"duplicate", base, []Range{{100000, 10}, {100000, 10}}, []Range{{100000, 10}}},
		{"overlap", base, []Range{{100000, 100}, {100050, 100}}, []Range{{100000, 10}}},
		{"range includes uid", Identity{UID: 100050, GID: 1000}, []Range{{100000, 100}}, []Range{{100000, 100}}},
		{"range includes gid", Identity{UID: 1000, GID: 100050}, []Range{{100000, 100}}, []Range{{100000, 100}}},
		{"size mismatch", base, []Range{{100000, 10}}, []Range{{100000, 20}}},
		{"overflow", base, []Range{{MaxID, 2}}, []Range{{100000, 10}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := BuildPlan(tc.ident, tc.subuid, tc.subgid); err == nil {
				t.Fatal("expected error, got none")
			}
		})
	}
}

func TestBuildPlanTooManyRanges(t *testing.T) {
	ranges := make([]Range, MaxExtents)
	for i := range ranges {
		ranges[i] = Range{Start: uint64(100000 + i*10), Length: 10}
	}
	if _, err := BuildPlan(Identity{UID: 1000, GID: 1000}, ranges, []Range{{100000, 10}}); err == nil {
		t.Fatal("expected too-many-ranges error")
	}
}

func TestParseAndVerifyReadback(t *testing.T) {
	expected := []Mapping{{0, 1000, 1}, {1, 100000, 65536}}
	text := "         0       1000          1\n         1     100000      65536\n"
	got, err := Parse([]byte(text))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("parsed = %#v, want %#v", got, expected)
	}
	if err := Verify(expected, got); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	reordered := []Mapping{got[1], got[0]}
	if err := Verify(expected, reordered); err != nil {
		t.Fatalf("Verify should ignore extent order: %v", err)
	}
	mismatched := []Mapping{{0, 1000, 1}, {1, 100001, 65536}}
	if err := Verify(expected, mismatched); err == nil {
		t.Fatal("expected mismatch error")
	}
	if err := Verify(expected, got[:1]); err == nil {
		t.Fatal("expected count mismatch error")
	}
}

func TestParseRejectsMalformedAndUnsafeMaps(t *testing.T) {
	cases := []string{
		"0 1000\n",
		"0 0 1\n",
		"0 1000 0\n",
		"abc 1000 1\n",
		"-1 1000 1\n",
		"0 1000 1\n0 2000 1\n",
		"0 1000 10\n5 2000 10\n",
		"0 1000 10\n10 1005 10\n",
		strings.Repeat("1 100000 1\n", MaxExtents+1),
	}
	for _, text := range cases {
		got, err := Parse([]byte(text))
		if err != nil {
			continue
		}
		// Too many valid entries are not rejected by Parse itself, only the
		// malformed/unsafe cases must fail.
		if strings.Count(text, "\n") > MaxExtents {
			t.Fatalf("Parse accepted an oversized map of %d entries", len(got))
		}
		t.Fatalf("Parse accepted unsafe map %q", text)
	}
}
