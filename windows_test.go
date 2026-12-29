package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestAdjacentWindowsCoverage(t *testing.T) {
	in := fixture()
	minutes := 30
	in.LookbackMinutes = &minutes
	got, err := analyze(in)
	if err != nil {
		t.Fatal(err)
	}
	w := got.WindowComparison
	if w == nil || w.Direction != "unknown" || w.LookbackMinutes != 30 || w.Previous.Expected != 2 || w.Previous.Missing != 0 || w.Recent.Missing != 1 || w.Recent.Observed != 1 || w.Recent.ZeroTraffic != 1 || w.Recent.Burn != nil {
		t.Fatalf("unexpected windows: %+v", w)
	}
	if w.Previous.Start != in.Start || w.Previous.End != w.Recent.Start || w.Recent.Start != "2026-06-01T00:30:00Z" || w.Recent.End != in.End || w.Previous.Burn.Numerator != "5" || w.Previous.Burn.Denominator != "3" {
		t.Fatalf("bad boundaries or burn: %+v", w)
	}
	in.CSV = header + "2026-06-01T00:00:00Z,10000,5\n2026-06-01T00:30:00Z,1,1\n2026-06-01T00:45:00Z,0,0\n"
	got, err = analyze(in)
	if err != nil || got.WindowComparison.Direction != "unknown" || got.WindowComparison.Previous.Scope != "partial_observed_only" || got.WindowComparison.Previous.Burn == nil {
		t.Fatalf("partial trend fabricated: %+v %v", got.WindowComparison, err)
	}
}

func TestAdjacentWindowExactWeightedDirection(t *testing.T) {
	in := fixture()
	minutes := 30
	in.LookbackMinutes = &minutes
	const first = header + "2026-06-01T00:00:00Z,1,1\n2026-06-01T00:15:00Z,999,0\n"
	for _, tc := range []struct{ tail, direction string }{
		{"2026-06-01T00:30:00Z,10,0\n2026-06-01T00:45:00Z,990,1", "unchanged"},
		{"2026-06-01T00:30:00Z,1000,0\n2026-06-01T00:45:00Z,0,0", "lower"},
		{"2026-06-01T00:30:00Z,1000,2\n2026-06-01T00:45:00Z,0,0", "higher"},
		{"2026-06-01T00:30:00Z,0,0\n2026-06-01T00:45:00Z,0,0", "unknown"},
	} {
		in.CSV = first + tc.tail
		got, err := analyze(in)
		if err != nil || got.WindowComparison.Direction != tc.direction {
			t.Fatalf("expected %s: %+v (%v)", tc.direction, got.WindowComparison, err)
		}
	}
	in.CSV = header + "2026-06-01T00:00:00Z,1000000000000,1\n2026-06-01T00:15:00Z,0,0\n2026-06-01T00:30:00Z,1000000000000,2\n2026-06-01T00:45:00Z,0,0"
	got, err := analyze(in)
	if err != nil || got.WindowComparison.Direction != "higher" || got.WindowComparison.Previous.Burn.Decimal != got.WindowComparison.Recent.Burn.Decimal {
		t.Fatalf("tiny exact trend lost: %+v %v", got.WindowComparison, err)
	}
}

func TestAdjacentWindowValidationAndCompatibility(t *testing.T) {
	in := fixture()
	without, err := analyze(in)
	if err != nil || without.WindowComparison != nil {
		t.Fatal("feature must be opt-in")
	}
	for _, v := range []int{-1, 0, 14, 31, 45, int(^uint(0) >> 1)} {
		in.LookbackMinutes = &v
		if _, err := analyze(in); err == nil {
			t.Fatalf("invalid minutes %d", v)
		}
	}
	v := 15
	in.LookbackMinutes = &v
	raw, _ := json.Marshal(in)
	w := httptest.NewRecorder()
	routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/analyze", bytes.NewReader(raw)))
	if w.Code != 200 {
		t.Fatalf("HTTP %d", w.Code)
	}
	var got report
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.WindowComparison == nil {
		t.Fatal("missing HTTP report", err)
	}
	got.WindowComparison = nil
	a, _ := json.Marshal(without)
	b, _ := json.Marshal(got)
	if !bytes.Equal(a, b) {
		t.Fatal("optional analysis changed baseline")
	}
}
