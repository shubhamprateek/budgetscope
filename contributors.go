package main

import (
	"math/big"
	"sort"
)

const maxFailureContributors = 5

// A contributor is an observed time bucket, not a root cause. Rank by the
// count of failed requests, not the failure rate or the burn ratio.
type failureContributor struct {
	BucketIndex    int       `json:"bucket_index"`
	Start          string    `json:"start"`
	Requests       int64     `json:"requests"`
	Failures       int64     `json:"failures"`
	SharePercent   *quantity `json:"observed_failure_share_percent"`
	FailurePercent *quantity `json:"failure_percent"`
	Burn           *quantity `json:"burn_ratio"`
}

type failureContributors struct {
	Status              string               `json:"status"`
	FailedBuckets       int                  `json:"failed_buckets"`
	RepresentedFailures int64                `json:"represented_failures"`
	OtherFailures       int64                `json:"other_failures"`
	RepresentedShare    *quantity            `json:"represented_share_percent"`
	Top                 []failureContributor `json:"top"`
}

// summarizeContributors only considers validated positive-failure buckets.
// The whole observed window is the denominator; missing buckets contribute
// neither requests nor failures. The input timeline is never reordered.
func summarizeContributors(buckets []bucket, requests, failures int64, target *big.Rat) failureContributors {
	out := failureContributors{Status: "no_observed_traffic", Top: []failureContributor{}}
	if requests == 0 {
		return out
	}
	out.Status = "no_observed_failures"
	if failures == 0 {
		return out
	}
	out.Status = "observed_failures"
	indices := make([]int, 0, len(buckets))
	for i, b := range buckets {
		if b.State == "observed" && *b.Failures > 0 {
			indices = append(indices, i)
		}
	}
	out.FailedBuckets = len(indices)
	sort.Slice(indices, func(i, j int) bool {
		a, b := indices[i], indices[j]
		if *buckets[a].Failures != *buckets[b].Failures {
			return *buckets[a].Failures > *buckets[b].Failures
		}
		return a < b // Earlier UTC bucket wins ties.
	})
	for _, i := range indices[:min(maxFailureContributors, len(indices))] {
		b := buckets[i]
		count := *b.Failures
		out.RepresentedFailures += count
		out.Top = append(out.Top, failureContributor{
			BucketIndex: i, Start: b.Start, Requests: *b.Requests, Failures: count,
			SharePercent:   exact(percent(ratio(count, failures))),
			FailurePercent: b.FailurePercent,
			Burn:           calculateBudget(*b.Requests, count, "", target).Burn,
		})
	}
	out.OtherFailures = failures - out.RepresentedFailures
	out.RepresentedShare = exact(percent(ratio(out.RepresentedFailures, failures)))
	return out
}
