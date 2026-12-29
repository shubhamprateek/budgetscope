package main

import (
	"math/big"
	"time"
)

// windowMetrics deliberately distinguishes unknown coverage from observed zero
// traffic. Its burn ratio always describes only the supplied requests.
type windowMetrics struct {
	Start           string    `json:"start"`
	End             string    `json:"end"`
	Expected        int       `json:"expected_buckets"`
	Observed        int       `json:"observed_buckets"`
	Missing         int       `json:"missing_buckets"`
	ZeroTraffic     int       `json:"zero_traffic_buckets"`
	Requests        int64     `json:"observed_requests"`
	Failures        int64     `json:"observed_failures"`
	Scope           string    `json:"scope"`
	CoveragePercent *quantity `json:"coverage_percent"`
	Burn            *quantity `json:"burn_ratio"`
}

type windowComparison struct {
	LookbackMinutes int           `json:"lookback_minutes"`
	TargetPercent   string        `json:"target_percent"`
	Previous        windowMetrics `json:"previous"`
	Recent          windowMetrics `json:"recent"`
	Direction       string        `json:"direction"`
}

// The slices are disjoint, equal in duration and end at the selected end,
// not wall-clock time. Only fully observed nonempty windows support a trend.
func compareWindows(buckets []bucket, end time.Time, step time.Duration, count int, label string, target *big.Rat) *windowComparison {
	n := len(buckets)
	mid := end.Add(-time.Duration(count) * step)
	previous := summarizeWindow(buckets[n-2*count:n-count], mid, label, target)
	recent := summarizeWindow(buckets[n-count:], end, label, target)
	direction := "unknown"
	if previous.Missing == 0 && recent.Missing == 0 && previous.Requests > 0 && recent.Requests > 0 {
		// Both windows use the same target. Compare exact request-weighted
		// failure rates, rather than rounded burn or per-bucket averages.
		switch ratio(recent.Failures, recent.Requests).Cmp(ratio(previous.Failures, previous.Requests)) {
		case -1:
			direction = "lower"
		case 0:
			direction = "unchanged"
		case 1:
			direction = "higher"
		}
	}
	return &windowComparison{LookbackMinutes: count * int(step/time.Minute), TargetPercent: label, Previous: previous, Recent: recent, Direction: direction}
}

func summarizeWindow(buckets []bucket, end time.Time, label string, target *big.Rat) windowMetrics {
	out := windowMetrics{Start: buckets[0].Start, End: end.Format(timestampLayout), Expected: len(buckets)}
	for _, b := range buckets {
		switch b.State {
		case "missing":
			out.Missing++
		case "zero_traffic":
			out.Observed++
			out.ZeroTraffic++
		case "observed":
			out.Observed++
			out.Requests += *b.Requests
			out.Failures += *b.Failures
		}
	}
	out.CoveragePercent = exact(percent(ratio(int64(out.Observed), int64(out.Expected))))
	switch {
	case out.Requests == 0:
		out.Scope = "unknown_no_traffic"
	case out.Missing > 0:
		out.Scope = "partial_observed_only"
	default:
		out.Scope = "complete_observed_window"
	}
	out.Burn = calculateBudget(out.Requests, out.Failures, label, target).Burn
	return out
}
