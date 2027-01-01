# BudgetScope

A stateless, mobile-friendly Go workbench for learning request-based SLOs and error budgets. Use only synthetic or redacted, aggregated counts; never upload real customer data, credentials or production logs. No database, external API, accounts or paid dependencies.

## Run

Requires Go 1.24+.

```sh
go run .
# http://127.0.0.1:8080
go test -race ./...
go vet ./...
node --test test/*.test.cjs # optional, Node.js built-in test runner
docker build -t budgetscope .
docker run --rm -p 127.0.0.1:8080:8080 budgetscope
```

The host can set PORT. GET /healthz returns ok. GET /readyz returns ready until shutdown begins; a draining process is not ready. The stateless service can run on a free web host with idle spin-down; no disk is needed. Use HTTPS remotely and an ingress/body rate limit for publicly reachable deployments. No automatic deployment is configured.

## Analyze

Load the built-in sample or paste a CSV with exact header:

```csv
bucket_start,request_count,failed_count
2026-06-01T00:00:00Z,10000,5
2026-06-01T00:15:00Z,5000,20
2026-06-01T00:45:00Z,0,0
```

Start 2026-06-01T00:00:00Z, end 2026-06-01T01:00:00Z, interval 15 minutes, target 99.9%. Timestamps are UTC minute boundaries, start inclusive and end exclusive, aligned to the chosen start. Up to 31 days, 2,000 buckets, 384 KiB CSV and 512 KiB JSON. Counts must be decimal integers 0–10^12 and failures cannot exceed requests. Strictly increasing rows only; duplicate, misaligned, invalid or out-of-window timestamps are rejected. Target is a decimal string strictly between 0 and 100 with at most six fractional digits.

Coverage is observed bucket count divided by expected bucket count. An absent row is missing, not zero. A present row with zero requests is observed zero traffic, not 100% successful. If any bucket is missing, the full-window metrics are unknown: displayed metrics apply only to observed requests. If there are no observed requests, SLI, allowed and remaining failures, remaining fraction and burn are null. It is never an uptime guarantee.

## Math

For observed requests N > 0, failures F and target fraction S:

- SLI = (N − F)/N; the UI reports a percentage.
- Allowed failures (fractional mathematical allowance) = N × (1 − S).
- Remaining failures = allowed failures − F; may be negative.
- Remaining budget fraction = remaining failures / allowed failures. 1 is 100%, 0 exhausted, negative overspent.
- Burn = (F/N)/(1 − S). 1× is the target failure rate.

The sample has 75% bucket coverage, 15,000 observed requests and 25 failed. Its allowed failure budget is 15, remaining −10, remaining fraction −2/3 and burn 5/3. Missing traffic prevents conclusions about the full window. The server calculates exact reduced rational fractions using math/big. Decimal strings are rounded to six places for display, not used for calculations. Request-count totals remain safely below JavaScript's safe integer limit. JSON download preserves all exact numerator and denominator strings.

POST /api/analyze accepts JSON with start, end, interval_minutes, target_percent, and csv. It returns a report and the full expected bucket timeline including explicit missing states. Files are read in the browser, sent only on Analyze, and never persisted or included in server logs. The report download is local. All responses are no-store.

Design references: [Google SRE error budget policy](https://sre.google/workbook/error-budget-policy/) and [alerting on SLOs](https://sre.google/workbook/alerting-on-slos/). This is an educational single-window request-based model, not a replacement for production monitoring or multi-window alerting.

## What-if target comparison

Enter an optional second target in the form to compare error-budget allowance,
remaining failures and fraction, and burn against the same observed requests.
The sample compares 99.9% with 99.5%. With 15,000 observed requests and 25
failures the latter allows 75 failures, leaves 50 and has burn 1/3 instead of
5/3. The SLI does not change. Both scenarios apply only to observed requests
when buckets are missing and remain unknown when there is no traffic.

POST /api/analyze optionally accepts the same validated decimal percentage as
`compare_target_percent` (omit or set empty to use only the baseline). If set,
the JSON report contains a `comparison` object with target and exact budget
metrics. The original report fields are unchanged. Baseline and comparison
also include `budget_status`: remaining, exhausted, overspent or
unknown_no_traffic, computed from the exact remaining allowance even if the
rounded decimal display is zero. This is not a forecast, alert or claim about
an unobserved full window.

## Recent burn versus previous window

Set the optional compare-window length (e.g. 30 minutes) to inspect the two
immediately adjacent, nonoverlapping windows ending at the selected end.
The length must be a positive multiple of the bucket interval; both complete
time ranges must fit in the selected range. POST /api/analyze accepts
`lookback_minutes` as an optional integer and returns `window_comparison`
with coverage, observed request totals, exact burn and bounds for each range.
The comparison always uses the baseline target, not the what-if target.

Burn is request-weighted, not an average of bucket rates. A trend is
lower/higher/unchanged only if both windows have full bucket coverage and
nonzero observed traffic; otherwise direction is unknown even if partial
observed burn can be shown. It is not an alert, prediction, or uptime guarantee.

## Observed failure contributors

The report also identifies up to five observed buckets with the largest
failed-request counts (earliest UTC bucket wins ties). Each entry includes
its zero-based timeline index, request and failure counts, exact share of
all observed failures, failure percentage and baseline-target burn. The
summary includes the number of positive-failure buckets, combined share
and count represented by the top five, and remaining observed failures.
It excludes missing, zero-traffic and zero-failure buckets. With no observed
requests or no observed failures, the list is empty and the share is null,
rather than reporting an invented percentage.

The UI links each ranked interval to its original timeline page, and the
JSON download includes the same `failure_contributors` object. The ranking
does not use the optional what-if target, and missing intervals remain
unknown. A high-volume interval can contribute more failures even when its
failure rate is lower. This is a diagnostic starting point, not root-cause
analysis or a claim about failures in unobserved intervals.

## Sustained above-target burn

The additive `burn_episodes` report identifies contiguous runs of supplied
nonempty buckets whose exact failure rate is strictly above the baseline
target allowance (burn > 1×). Missing buckets and observed zero traffic
split a run because their burn is unknown; they do not prove recovery.
Buckets exactly at the target or below it split runs. No partial-bin
interpolation or estimation of missing requests is performed.

The top five runs are ranked by bucket count (duration), then earliest UTC
start. Each includes the original timeline start index, inclusive start,
exclusive end, observed request/failure totals, and request-weighted exact
burn. The total count of runs and above-target buckets plus represented
and remaining above-target buckets reconcile with the timeline. Unknown
buckets are counted separately. With no observed requests the status is
`no_observed_traffic`; with traffic but no above-target bucket it is
`no_above_target_buckets`. The dashboard links the run start to its timeline
page, and the JSON download retains exact rational burn.

This is a historical descriptive diagnostic, not alerting, root-cause
analysis, continuous outage duration or evidence about unsupplied traffic.
The what-if target does not change this baseline diagnostic.

## Receiver lifecycle and overload

Each process admits at most four concurrent analysis requests, including
requests still uploading a body. An excess request receives HTTP 503 with
`Retry-After: 1` before application-level body parsing; HTTP/1.x overload
and malformed or oversized upload responses close the connection rather than
draining a stalled body (the connection read deadline expires on rejection). Static
assets, liveness and readiness do not compete for analysis slots. Slots are
released on all terminal handler paths; clients can retry with bounded backoff.
Readiness does not mean spare capacity.

On SIGTERM or SIGINT, readiness becomes unavailable and new analyses are
rejected. The HTTP server stops accepting new connections and gives already
admitted requests up to 20 seconds to finish; an expired shutdown deadline
closes remaining connections and returns a process error. Cancellation is
checked before and after analysis; an already running bounded calculation is
not interrupted mid-operation. Limits are per process and do not replace
ingress-level connection or request-rate limits. No storage or cross-replica
coordination is needed for stateless analysis.
