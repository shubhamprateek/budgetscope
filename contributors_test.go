package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFailureContributorsRankAndShare(t *testing.T) {
	in := fixture()
	in.End = "2026-06-01T02:30:00Z"
	in.CSV = header + strings.Join([]string{
		"2026-06-01T00:00:00Z,10000,100",
		"2026-06-01T00:15:00Z,1,1", // Highest failure rate, not highest count.
		// 00:30 missing.
		"2026-06-01T00:45:00Z,0,0",
		"2026-06-01T01:00:00Z,50,0",
		"2026-06-01T01:15:00Z,200,100",
		"2026-06-01T01:30:00Z,150,60",
		"2026-06-01T01:45:00Z,100,10",
		"2026-06-01T02:00:00Z,100,20",
		"2026-06-01T02:15:00Z,200,5",
	}, "\n")
	out, err := analyze(in)
	if err != nil {
		t.Fatal(err)
	}
	d := out.FailureContributors
	if out.Scope != "partial_observed_only" || d.Status != "observed_failures" || d.FailedBuckets != 7 ||
		d.RepresentedFailures != 290 || d.OtherFailures != 6 || out.Failures != 296 || len(d.Top) != 5 {
		t.Fatalf("incorrect diagnostic: %+v", d)
	}
	for i, index := range []int{0, 5, 6, 8, 7} {
		c := d.Top[i]
		if c.BucketIndex != index || c.Start != out.Buckets[index].Start || c.Failures != *out.Buckets[index].Failures ||
			c.Requests != *out.Buckets[index].Requests {
			t.Fatalf("rank %d: %+v", i, c)
		}
	}
	if d.RepresentedShare.Numerator != "3625" || d.RepresentedShare.Denominator != "37" {
		t.Fatalf("incorrect combined share: %+v", d.RepresentedShare)
	}
	first := d.Top[0]
	if first.SharePercent.Numerator != "1250" || first.SharePercent.Denominator != "37" ||
		first.FailurePercent.Numerator != "1" || first.Burn.Numerator != "10" || first.Burn.Denominator != "1" {
		t.Fatalf("incorrect per-bucket metrics: %+v", first)
	}
	// What-if target must not affect diagnostic rankings, rates, or baseline burn.
	in.CompareTargetPercent = "99.99"
	compared, err := analyze(in)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(d)
	b, _ := json.Marshal(compared.FailureContributors)
	if !bytes.Equal(a, b) {
		t.Fatal("what-if target changed baseline diagnostics")
	}
}

func TestFailureContributorsEmptyAndPartial(t *testing.T) {
	for _, tc := range []struct {
		name, raw, status string
	}{
		{"all missing", header, "no_observed_traffic"},
		{"zero traffic", header + "2026-06-01T00:00:00Z,0,0", "no_observed_traffic"},
		{"healthy observed", header + "2026-06-01T00:00:00Z,123,0", "no_observed_failures"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := fixture()
			in.CSV = tc.raw
			out, err := analyze(in)
			if err != nil {
				t.Fatal(err)
			}
			d := out.FailureContributors
			if d.Status != tc.status || d.Top == nil || len(d.Top) != 0 ||
				d.RepresentedShare != nil || d.FailedBuckets != 0 || d.RepresentedFailures != 0 || d.OtherFailures != 0 || out.Missing == 0 {
				t.Fatalf("unexpected empty diagnostics: %+v", d)
			}
		})
	}
}

func TestFailureContributorsMaximumWindow(t *testing.T) {
	in := fixture()
	in.IntervalMinutes = 1
	start, _ := parseTime(in.Start)
	in.End = start.Add(maxBuckets * time.Minute).Format(timestampLayout)
	in.TargetPercent = "99.999999"
	var csv strings.Builder
	csv.WriteString(header)
	for i := 0; i < maxBuckets; i++ {
		fmt.Fprintf(&csv, "%s,%d,%d\n", start.Add(time.Duration(i)*time.Minute).Format(timestampLayout), maxBucketCount, maxBucketCount)
	}
	in.CSV = csv.String()
	out, err := analyze(in)
	if err != nil {
		t.Fatal(err)
	}
	d := out.FailureContributors
	if len(d.Top) != maxFailureContributors || d.FailedBuckets != maxBuckets ||
		d.RepresentedFailures != maxFailureContributors*maxBucketCount ||
		d.OtherFailures != (maxBuckets-maxFailureContributors)*maxBucketCount ||
		d.RepresentedShare.Numerator != "1" || d.RepresentedShare.Denominator != "4" {
		t.Fatalf("wrong bounded diagnostic: %+v", d)
	}
	for i, c := range d.Top {
		if c.BucketIndex != i || c.SharePercent.Numerator != "1" || c.SharePercent.Denominator != "20" || c.Burn.Numerator != "100000000" {
			t.Fatalf("incorrect tied maximum %d: %+v", i, c)
		}
	}
}

func TestFailureContributorsHTTP(t *testing.T) {
	body, _ := json.Marshal(fixture())
	w := httptest.NewRecorder()
	routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/analyze", bytes.NewReader(body)))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var out report
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	d := out.FailureContributors
	if d.Status != "observed_failures" || len(d.Top) != 2 || d.Top[0].BucketIndex != 1 ||
		d.Top[0].SharePercent.Numerator != "80" || d.RepresentedShare.Numerator != "100" || d.OtherFailures != 0 {
		t.Fatalf("wrong HTTP diagnostic: %+v", d)
	}
}
