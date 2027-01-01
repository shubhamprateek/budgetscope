package main

import (
	"math/big"
	"sort"
	"time"
)

const maxBurnEpisodes = 5

// A burn episode is a contiguous run of observed nonempty buckets whose
// exact failure rate exceeds the baseline allowance. Unknown buckets
// interrupt runs rather than establishing recovery.
type burnEpisode struct {
	StartIndex int       `json:"start_bucket_index"`
	Start      string    `json:"start"`
	End        string    `json:"end_exclusive"`
	Buckets    int       `json:"buckets"`
	Requests   int64     `json:"observed_requests"`
	Failures   int64     `json:"observed_failures"`
	Burn       *quantity `json:"burn_ratio"`
}

type burnEpisodes struct {
	Status             string        `json:"status"`
	Episodes           int           `json:"episodes"`
	AboveTargetBuckets int           `json:"above_target_buckets"`
	UnknownBuckets     int           `json:"unknown_buckets"`
	RepresentedBuckets int           `json:"represented_buckets"`
	OtherBuckets       int           `json:"other_above_target_buckets"`
	Top                []burnEpisode `json:"top"`
}

// summarizeBurnEpisodes scans the dense validated timeline once and ranks
// completed runs by duration (bucket count), then earliest start. The exact
// per-bucket comparison does not use rounded display values.
func summarizeBurnEpisodes(buckets []bucket, start time.Time, step time.Duration, target *big.Rat) burnEpisodes {
	out := burnEpisodes{Status: "no_observed_traffic", Top: []burnEpisode{}}
	allowedRate := new(big.Rat).Quo(new(big.Rat).Sub(ratio(100, 1), target), ratio(100, 1))
	runs := make([]burnEpisode, 0)
	var active burnEpisode
	closeRun := func(endIndex int) {
		if active.Buckets == 0 {
			return
		}
		active.End = start.Add(time.Duration(endIndex) * step).Format(timestampLayout)
		runs = append(runs, active)
		active = burnEpisode{}
	}
	for i, b := range buckets {
		if b.State != "observed" {
			out.UnknownBuckets++
			closeRun(i)
			continue
		}
		out.Status = "no_above_target_buckets"
		if ratio(*b.Failures, *b.Requests).Cmp(allowedRate) <= 0 {
			closeRun(i)
			continue
		}
		if active.Buckets == 0 {
			active.StartIndex = i
			active.Start = b.Start
		}
		active.Buckets++
		active.Requests += *b.Requests
		active.Failures += *b.Failures
		out.AboveTargetBuckets++
	}
	closeRun(len(buckets))
	if len(runs) == 0 {
		return out
	}
	out.Status = "observed_above_target"
	out.Episodes = len(runs)
	sort.Slice(runs, func(i, j int) bool {
		if runs[i].Buckets != runs[j].Buckets {
			return runs[i].Buckets > runs[j].Buckets
		}
		return runs[i].StartIndex < runs[j].StartIndex
	})
	for _, run := range runs[:min(maxBurnEpisodes, len(runs))] {
		// Aggregate request-weighted burn, not an average of bucket rates.
		run.Burn = exact(new(big.Rat).Quo(ratio(run.Failures, run.Requests), allowedRate))
		out.Top = append(out.Top, run)
		out.RepresentedBuckets += run.Buckets
	}
	out.OtherBuckets = out.AboveTargetBuckets - out.RepresentedBuckets
	return out
}
