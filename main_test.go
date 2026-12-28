package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const header = "bucket_start,request_count,failed_count\n"

func fixture() request {
	return request{Start: "2026-06-01T00:00:00Z", End: "2026-06-01T01:00:00Z", IntervalMinutes: 15, TargetPercent: "99.9", CSV: header + "2026-06-01T00:00:00Z,10000,5\n2026-06-01T00:15:00Z,5000,20\n2026-06-01T00:45:00Z,0,0\n"}
}

func TestObservedBudgetAndCoverage(t *testing.T) {
	got, err := analyze(fixture())
	if err != nil {
		t.Fatal(err)
	}
	if got.Scope != "partial_observed_only" || got.Expected != 4 || got.Missing != 1 || got.ZeroTraffic != 1 || got.Observed != 3 || got.Requests != 15000 || got.Failures != 25 {
		t.Fatalf("wrong report %+v", got)
	}
	for _, check := range []struct {
		q    *quantity
		n, d string
	}{
		{got.CoveragePercent, "75", "1"}, {got.SLIPercent, "599", "6"}, {got.AllowedFailures, "15", "1"}, {got.RemainingFailures, "-10", "1"}, {got.RemainingFraction, "-2", "3"}, {got.Burn, "5", "3"},
	} {
		if check.q == nil || check.q.Numerator != check.n || check.q.Denominator != check.d {
			t.Fatalf("wrong rational %+v want %s/%s", check.q, check.n, check.d)
		}
	}
	if got.Buckets[2].State != "missing" || got.Buckets[2].Requests != nil || got.Buckets[2].FailurePercent != nil || got.Buckets[3].State != "zero_traffic" || got.Buckets[3].Requests == nil || *got.Buckets[3].Requests != 0 || got.Buckets[3].FailurePercent != nil {
		t.Fatal("missing and zero buckets conflated")
	}
	if *got.Buckets[0].Requests != 10000 || *got.Buckets[1].Requests != 5000 || *got.Buckets[0].Failures != 5 || *got.Buckets[1].Failures != 20 {
		t.Fatal("bucket counts aliased")
	}
}

func TestZeroAndCompleteCoverage(t *testing.T) {
	in := fixture()
	for _, csv := range []string{header, header + "2026-06-01T00:00:00Z,0,0"} {
		in.CSV = csv
		got, err := analyze(in)
		if err != nil {
			t.Fatal(err)
		}
		if got.Scope != "unknown_no_traffic" || got.SLIPercent != nil || got.Burn != nil || got.AllowedFailures != nil || got.RemainingFailures != nil || got.RemainingFraction != nil {
			t.Fatal("fabricated metrics for no traffic")
		}
	}
	in.CSV = header + "2026-06-01T00:00:00Z,1,1\n2026-06-01T00:15:00Z,999,0\n2026-06-01T00:30:00Z,0,0\n2026-06-01T00:45:00Z,0,0"
	got, err := analyze(in)
	if err != nil {
		t.Fatal(err)
	}
	if got.Scope != "complete_observed_window" || got.Burn.Numerator != "1" || got.Burn.Denominator != "1" || got.RemainingFailures.Numerator != "0" {
		t.Fatalf("wrong complete report %+v", got)
	}
	in.CSV = header + "2026-06-01T00:00:00Z,10,0"
	got, err = analyze(in)
	if err != nil || got.Burn.Numerator != "0" || got.RemainingFraction.Numerator != "1" {
		t.Fatal("zero errors must leave full observed budget")
	}
}

func TestInvalidInput(t *testing.T) {
	bad := []string{
		"bad\n", header + "2026-06-01T00:00:00Z,1,2",
		header + "2026-06-01T00:00:00Z,-1,0",
		header + "2026-06-01T00:00:00Z,1.5,0",
		header + "2026-06-01T00:00:00Z,1000000000001,0",
		header + "2026-06-01T00:00:00Z,999999999999999999999999999,0",
		header + "2026-06-01T00:00:00Z,1,0\n2026-06-01T00:00:00Z,2,0",
		header + "2026-06-01T00:15:00Z,1,0\n2026-06-01T00:00:00Z,1,0",
		header + "2026-06-01T00:01:00Z,1,0",
		header + "2026-06-01T01:00:00Z,1,0",
		header + "2026-05-31T23:45:00Z,1,0",
		header + "2026-06-01T00:00:01Z,1,0",
		header + "2026-06-01T00:00:00+00:00,1,0",
		header + "2026-06-01T00:00:00Z,1,0,extra",
		strings.Repeat("x", maxCSV+1),
	}
	for i, raw := range bad {
		in := fixture()
		in.CSV = raw
		if _, err := analyze(in); err == nil {
			t.Errorf("accepted invalid CSV case %d", i)
		}
	}
	for _, target := range []string{"0", "100", "101", "99.9999999", "NaN", "1e2", "-1", ""} {
		in := fixture()
		in.TargetPercent = target
		if _, err := analyze(in); err == nil {
			t.Errorf("accepted target %q", target)
		}
	}
	for _, mutate := range []func(*request){
		func(r *request) { r.Start = r.End },
		func(r *request) { r.IntervalMinutes = 0 },
		func(r *request) { r.IntervalMinutes = 7 },
		func(r *request) { r.End = "2026-08-01T01:00:00Z" },
		func(r *request) { r.End = "2026-06-03T01:00:00Z"; r.IntervalMinutes = 1 },
	} {
		in := fixture()
		mutate(&in)
		if _, err := analyze(in); err == nil {
			t.Error("accepted invalid window")
		}
	}
}

func TestHTTP(t *testing.T) {
	handler := routes()
	for _, route := range []string{"/", "/app.js", "/style.css", "/healthz"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", route, nil))
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || w.Body.Len() == 0 {
			t.Fatalf("bad asset %s", route)
		}
	}
	raw, _ := json.Marshal(fixture())
	for _, tc := range []struct {
		method, body string
		status       int
	}{
		{"GET", "", 405}, {"POST", string(raw), 200}, {"POST", string(raw) + " {}", 400}, {"POST", `{"extra":1}`, 400}, {"POST", strings.Repeat(" ", maxBody+1), 413},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(tc.method, "/api/analyze", bytes.NewBufferString(tc.body)))
		if w.Code != tc.status {
			t.Fatalf("got %d expected %d", w.Code, tc.status)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cache header missing")
		}
		if tc.status == 200 {
			var got report
			if json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Burn.Numerator != "5" {
				t.Fatal("unexpected result")
			}
		}
	}
	_ = http.StatusOK
}
