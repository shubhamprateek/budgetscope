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

func episodeInput(count int, rows map[int][2]int64) request {
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	var data strings.Builder
	data.WriteString(header)
	for i := 0; i < count; i++ {
		if r, ok := rows[i]; ok {
			fmt.Fprintf(&data, "%s,%d,%d\n", start.Add(time.Duration(i)*time.Minute).Format(timestampLayout), r[0], r[1])
		}
	}
	return request{Start: start.Format(timestampLayout), End: start.Add(time.Duration(count) * time.Minute).Format(timestampLayout), IntervalMinutes: 1, TargetPercent: "99.9", CSV: data.String()}
}

func TestBurnEpisodesExactThresholdAndUnknownBoundaries(t *testing.T) {
	in := episodeInput(12, map[int][2]int64{
		0: {1000, 2}, 1: {10000, 11}, // two adjacent above-target buckets; weighted 13/11 burn
		2: {1000, 1}, // exact equality breaks
		3: {1000, 2},
		// 4 missing breaks
		5: {1000, 3}, 6: {0, 0}, // zero traffic breaks
		7:  {1_000_000_000_000, 1_000_000_001}, // rounds to 1.000000 but actually above
		8:  {1_000_000_000_000, 999_999_999},   // actually below
		9:  {1000, 0},
		10: {1000, 2}, 11: {1000, 2},
	})
	got, err := analyze(in)
	if err != nil {
		t.Fatal(err)
	}
	e := got.BurnEpisodes
	if e.Status != "observed_above_target" || e.Episodes != 5 || e.AboveTargetBuckets != 7 || e.UnknownBuckets != 2 || e.RepresentedBuckets != 7 || e.OtherBuckets != 0 || len(e.Top) != 5 {
		t.Fatalf("bad summary: %+v", e)
	}
	first := e.Top[0]
	if first.StartIndex != 0 || first.Start != in.Start || first.End != "2026-06-01T00:02:00Z" || first.Buckets != 2 || first.Requests != 11000 || first.Failures != 13 || first.Burn.Numerator != "13" || first.Burn.Denominator != "11" {
		t.Fatalf("bad weighted episode: %+v", first)
	}
	if e.Top[1].StartIndex != 10 || e.Top[1].End != in.End || e.Top[2].StartIndex != 3 || e.Top[3].StartIndex != 5 || e.Top[4].StartIndex != 7 || e.Top[4].Burn.Decimal != "1.000000" {
		t.Fatalf("bad ordering or exact classification: %+v", e.Top)
	}
	in.CompareTargetPercent = "99"
	other, err := analyze(in)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(e)
	b, _ := json.Marshal(other.BurnEpisodes)
	if !bytes.Equal(a, b) {
		t.Fatal("what-if target changed baseline diagnostic")
	}
}

func TestBurnEpisodesBoundedRankingAndNoTraffic(t *testing.T) {
	rows := map[int][2]int64{}
	for i := 0; i < 20; i += 2 {
		rows[i] = [2]int64{10, 1}
	}
	got, err := analyze(episodeInput(20, rows))
	if err != nil {
		t.Fatal(err)
	}
	e := got.BurnEpisodes
	if e.Episodes != 10 || e.AboveTargetBuckets != 10 || e.UnknownBuckets != 10 || len(e.Top) != 5 || e.RepresentedBuckets != 5 || e.OtherBuckets != 5 {
		t.Fatalf("bad capped runs: %+v", e)
	}
	for i, r := range e.Top {
		if r.StartIndex != 2*i || r.Buckets != 1 {
			t.Fatal(r)
		}
	}
	for _, tc := range []struct {
		rows    map[int][2]int64
		status  string
		unknown int
	}{
		{nil, "no_observed_traffic", 2}, {map[int][2]int64{0: {0, 0}}, "no_observed_traffic", 2},
		{map[int][2]int64{0: {1000, 1}}, "no_above_target_buckets", 1},
	} {
		r, err := analyze(episodeInput(2, tc.rows))
		if err != nil || r.BurnEpisodes.Status != tc.status || r.BurnEpisodes.UnknownBuckets != tc.unknown || r.BurnEpisodes.Top == nil || len(r.BurnEpisodes.Top) != 0 {
			t.Fatalf("bad empty state %+v %v", r.BurnEpisodes, err)
		}
	}
}

func TestBurnEpisodesMaxBucketsAndHTTP(t *testing.T) {
	rows := map[int][2]int64{}
	for i := 0; i < maxBuckets; i++ {
		rows[i] = [2]int64{maxBucketCount, maxBucketCount}
	}
	in := episodeInput(maxBuckets, rows)
	got, err := analyze(in)
	if err != nil {
		t.Fatal(err)
	}
	e := got.BurnEpisodes
	if e.Episodes != 1 || e.AboveTargetBuckets != maxBuckets || e.Top[0].Requests != maxBucketCount*maxBuckets || e.Top[0].Failures != maxBucketCount*maxBuckets || e.Top[0].End != in.End || e.Top[0].Burn.Numerator != "1000" {
		t.Fatalf("max totals: %+v", e)
	}
	body, _ := json.Marshal(in)
	w := httptest.NewRecorder()
	routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/analyze", bytes.NewReader(body)))
	var response report
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.BurnEpisodes.AboveTargetBuckets != maxBuckets {
		t.Fatalf("HTTP status %d", w.Code)
	}
}
