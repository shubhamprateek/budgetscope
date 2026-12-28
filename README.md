# BudgetScope

A stateless, mobile-friendly Go workbench for learning request-based SLOs and error budgets. Use only synthetic or redacted, aggregated counts; never upload real customer data, credentials or production logs. No database, external API, accounts or paid dependencies.

## Run

Requires Go 1.24+.

```sh
go run .
# http://127.0.0.1:8080
go test -race ./...
go vet ./...
docker build -t budgetscope .
docker run --rm -p 127.0.0.1:8080:8080 budgetscope
```

The host can set PORT. GET /healthz returns ok. The stateless service can run on a free web host with idle spin-down; no disk is needed. Use HTTPS remotely and an ingress/body rate limit for publicly reachable deployments. No automatic deployment is configured.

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
