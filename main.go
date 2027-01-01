package main

import (
	"embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed web/*
var assets embed.FS

const (
	maxBody         = 512 << 10
	maxCSV          = 384 << 10
	maxBuckets      = 2000
	maxBucketCount  = int64(1_000_000_000_000)
	timestampLayout = "2006-01-02T15:04:05Z"
)

var percentage = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,6})?$`)
var integer = regexp.MustCompile(`^[0-9]{1,13}$`)

type request struct {
	Start                string `json:"start"`
	End                  string `json:"end"`
	IntervalMinutes      int    `json:"interval_minutes"`
	TargetPercent        string `json:"target_percent"`
	CompareTargetPercent string `json:"compare_target_percent,omitempty"`
	LookbackMinutes      *int   `json:"lookback_minutes,omitempty"`
	CSV                  string `json:"csv"`
}

// Quantities are exact reduced fractions plus rounded decimal text for display.
// They are strings in JSON, preserving precision when read in JavaScript.
type quantity struct {
	Numerator   string `json:"numerator"`
	Denominator string `json:"denominator"`
	Decimal     string `json:"decimal"`
}

func exact(r *big.Rat) *quantity {
	return &quantity{r.Num().String(), r.Denom().String(), r.FloatString(6)}
}
func ratio(n, d int64) *big.Rat   { return big.NewRat(n, d) }
func percent(r *big.Rat) *big.Rat { return new(big.Rat).Mul(r, ratio(100, 1)) }

type bucket struct {
	Start          string    `json:"start"`
	State          string    `json:"state"`
	Requests       *int64    `json:"requests"`
	Failures       *int64    `json:"failures"`
	FailurePercent *quantity `json:"failure_percent"`
}

// A target scenario describes exactly the same observed request totals.
// It does not estimate traffic for missing buckets or forecast future requests.
type scenario struct {
	TargetPercent     string    `json:"target_percent"`
	BudgetStatus      string    `json:"budget_status"`
	AllowedFailures   *quantity `json:"allowed_failures"`
	RemainingFailures *quantity `json:"remaining_failures"`
	RemainingFraction *quantity `json:"remaining_fraction"`
	Burn              *quantity `json:"burn_ratio"`
}

type report struct {
	Start               string              `json:"start"`
	End                 string              `json:"end"`
	IntervalMinutes     int                 `json:"interval_minutes"`
	TargetPercent       string              `json:"target_percent"`
	Expected            int                 `json:"expected_buckets"`
	Observed            int                 `json:"observed_buckets"`
	Missing             int                 `json:"missing_buckets"`
	ZeroTraffic         int                 `json:"zero_traffic_buckets"`
	Requests            int64               `json:"observed_requests"`
	Failures            int64               `json:"observed_failures"`
	Scope               string              `json:"scope"`
	BudgetStatus        string              `json:"budget_status"`
	Comparison          *scenario           `json:"comparison,omitempty"`
	WindowComparison    *windowComparison   `json:"window_comparison,omitempty"`
	CoveragePercent     *quantity           `json:"coverage_percent"`
	SLIPercent          *quantity           `json:"sli_percent"`
	AllowedFailures     *quantity           `json:"allowed_failures"`
	RemainingFailures   *quantity           `json:"remaining_failures"`
	RemainingFraction   *quantity           `json:"remaining_fraction"`
	Burn                *quantity           `json:"burn_ratio"`
	Buckets             []bucket            `json:"buckets"`
	FailureContributors failureContributors `json:"failure_contributors"`
	BurnEpisodes        burnEpisodes        `json:"burn_episodes"`
}

func parseTime(value string) (time.Time, error) {
	t, err := time.Parse(timestampLayout, value)
	if err != nil || t.Format(timestampLayout) != value || t.Second() != 0 || t.Year() < 2000 || t.Year() > 2100 {
		return time.Time{}, errors.New("use UTC timestamps on minute boundaries (YYYY-MM-DDTHH:MM:00Z), years 2000–2100")
	}
	return t, nil
}

func parseCount(value string) (int64, error) {
	if !integer.MatchString(value) {
		return 0, errors.New("counts must be nonnegative decimal integers")
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n > maxBucketCount {
		return 0, errors.New("count exceeds 1,000,000,000,000 per bucket")
	}
	return n, nil
}

func analyze(in request) (report, error) {
	var out report
	start, err := parseTime(in.Start)
	if err != nil {
		return out, fmt.Errorf("start: %w", err)
	}
	end, err := parseTime(in.End)
	if err != nil {
		return out, fmt.Errorf("end: %w", err)
	}
	if in.IntervalMinutes < 1 || in.IntervalMinutes > 1440 {
		return out, errors.New("interval must be 1–1440 minutes")
	}
	step := time.Duration(in.IntervalMinutes) * time.Minute
	duration := end.Sub(start)
	if duration <= 0 || duration > 31*24*time.Hour || duration%step != 0 {
		return out, errors.New("window must be positive, at most 31 days, and divisible by the interval")
	}
	n := int(duration / step)
	if n > maxBuckets {
		return out, fmt.Errorf("window allows at most %d buckets", maxBuckets)
	}
	if in.LookbackMinutes != nil && (*in.LookbackMinutes <= 0 || *in.LookbackMinutes%in.IntervalMinutes != 0 || *in.LookbackMinutes/in.IntervalMinutes > n/2) {
		return out, errors.New("lookback must be a positive multiple of the interval, with room for two adjacent windows")
	}
	target, err := parseTarget(in.TargetPercent)
	if err != nil {
		return out, fmt.Errorf("target: %w", err)
	}
	var comparisonTarget *big.Rat
	if in.CompareTargetPercent != "" {
		comparisonTarget, err = parseTarget(in.CompareTargetPercent)
		if err != nil {
			return out, fmt.Errorf("comparison target: %w", err)
		}
	}
	if len(in.CSV) > maxCSV {
		return out, errors.New("CSV exceeds 384 KiB")
	}
	out = report{Start: in.Start, End: in.End, IntervalMinutes: in.IntervalMinutes, TargetPercent: in.TargetPercent, Expected: n, Buckets: make([]bucket, n)}
	for i := range out.Buckets {
		out.Buckets[i] = bucket{Start: start.Add(time.Duration(i) * step).Format(timestampLayout), State: "missing"}
	}
	r := csv.NewReader(strings.NewReader(in.CSV))
	r.FieldsPerRecord = 3
	header, err := r.Read()
	if err != nil || strings.Join(header, ",") != "bucket_start,request_count,failed_count" {
		return report{}, errors.New("CSV header must be bucket_start,request_count,failed_count")
	}
	last := -1
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return report{}, errors.New("invalid CSV row; expected exactly three fields")
		}
		t, err := parseTime(row[0])
		if err != nil {
			return report{}, fmt.Errorf("row %d: %w", out.Observed+2, err)
		}
		delta := t.Sub(start)
		if t.Before(start) || !t.Before(end) || delta%step != 0 {
			return report{}, errors.New("bucket must be within the selected window and aligned to its start")
		}
		i := int(delta / step)
		if i <= last {
			return report{}, errors.New("bucket timestamps must be strictly increasing (no duplicates)")
		}
		last = i
		requests, err := parseCount(row[1])
		if err != nil {
			return report{}, err
		}
		failures, err := parseCount(row[2])
		if err != nil {
			return report{}, err
		}
		if failures > requests {
			return report{}, errors.New("failed_count must not exceed request_count")
		}
		// At most 2,000 buckets x 10^12: totals cannot overflow int64 or JS's safe integer.
		out.Requests += requests
		out.Failures += failures
		out.Observed++
		b := &out.Buckets[i]
		b.Requests = &requests
		b.Failures = &failures
		if requests == 0 {
			b.State = "zero_traffic"
			out.ZeroTraffic++
		} else {
			b.State = "observed"
			b.FailurePercent = exact(percent(ratio(failures, requests)))
		}
	}
	out.Missing = out.Expected - out.Observed
	out.CoveragePercent = exact(percent(ratio(int64(out.Observed), int64(out.Expected))))
	switch {
	case out.Requests == 0:
		out.Scope = "unknown_no_traffic"
	case out.Missing > 0:
		out.Scope = "partial_observed_only"
	default:
		out.Scope = "complete_observed_window"
	}
	out.FailureContributors = summarizeContributors(out.Buckets, out.Requests, out.Failures, target)
	out.BurnEpisodes = summarizeBurnEpisodes(out.Buckets, start, step, target)
	baseline := calculateBudget(out.Requests, out.Failures, in.TargetPercent, target)
	out.BudgetStatus = baseline.BudgetStatus
	out.AllowedFailures = baseline.AllowedFailures
	out.RemainingFailures = baseline.RemainingFailures
	out.RemainingFraction = baseline.RemainingFraction
	out.Burn = baseline.Burn
	if comparisonTarget != nil {
		comparison := calculateBudget(out.Requests, out.Failures, in.CompareTargetPercent, comparisonTarget)
		out.Comparison = &comparison
	}
	if out.Requests > 0 {
		out.SLIPercent = exact(percent(ratio(out.Requests-out.Failures, out.Requests)))
	}
	if in.LookbackMinutes != nil {
		out.WindowComparison = compareWindows(out.Buckets, end, step, *in.LookbackMinutes/in.IntervalMinutes, in.TargetPercent, target)
	}
	return out, nil
}

func parseTarget(value string) (*big.Rat, error) {
	if !percentage.MatchString(value) {
		return nil, errors.New("must be a decimal percentage with up to six fractional digits")
	}
	target, ok := new(big.Rat).SetString(value)
	if !ok || target.Sign() <= 0 || target.Cmp(ratio(100, 1)) >= 0 {
		return nil, errors.New("must be strictly greater than 0 and below 100")
	}
	return target, nil
}

func calculateBudget(requests, failures int64, label string, target *big.Rat) scenario {
	result := scenario{TargetPercent: label, BudgetStatus: "unknown_no_traffic"}
	if requests == 0 {
		return result
	}
	errorRate := new(big.Rat).Sub(ratio(1, 1), new(big.Rat).Quo(target, ratio(100, 1)))
	allowed := new(big.Rat).Mul(ratio(requests, 1), errorRate)
	remaining := new(big.Rat).Sub(allowed, ratio(failures, 1))
	// Classify using exact fractions, never the rounded decimal display.
	switch remaining.Sign() {
	case -1:
		result.BudgetStatus = "overspent"
	case 0:
		result.BudgetStatus = "exhausted"
	default:
		result.BudgetStatus = "remaining"
	}
	result.AllowedFailures = exact(allowed)
	result.RemainingFailures = exact(remaining)
	result.RemainingFraction = exact(new(big.Rat).Quo(remaining, allowed))
	result.Burn = exact(new(big.Rat).Quo(ratio(failures, requests), errorRate))
	return result
}

func jsonResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// rejectUnread prevents net/http's HTTP/1.x automatic body drain from
// delaying an error response for an upload we intentionally reject.
func rejectUnread(w http.ResponseWriter, r *http.Request, status int, message string) {
	if r.ProtoMajor == 1 {
		r.Close = true
		w.Header().Set("Connection", "close")
		// The server may still close/drain its original body after this
		// handler returns. Expire only the read side of this connection so
		// an uncooperative peer cannot hold up shutdown waiting for bytes.
		// Test or wrapped writers may not expose deadline control.
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
	}
	jsonResponse(w, status, map[string]string{"error": message})
}

func api(gate *analysisAdmission, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		rejectUnread(w, r, http.StatusMethodNotAllowed, "use POST")
		return
	}
	// Reserve capacity before reading the body, including slow uploads.
	if !gate.tryAcquire() {
		w.Header().Set("Retry-After", "1")
		rejectUnread(w, r, http.StatusServiceUnavailable, "analysis capacity unavailable; try again")
		return
	}
	defer gate.release()
	if r.Context().Err() != nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var in request
	if err := dec.Decode(&in); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			rejectUnread(w, r, http.StatusRequestEntityTooLarge, "request exceeds 512 KiB")
		} else {
			rejectUnread(w, r, http.StatusBadRequest, "invalid analysis request")
		}
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			rejectUnread(w, r, http.StatusRequestEntityTooLarge, "request exceeds 512 KiB")
		} else {
			rejectUnread(w, r, http.StatusBadRequest, "send one JSON object")
		}
		return
	}
	if r.Context().Err() != nil {
		return
	}
	result, err := analyze(in)
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		jsonResponse(w, 400, map[string]string{"error": err.Error()})
		return
	}
	jsonResponse(w, 200, result)
}

func routes() http.Handler {
	return routesWithAdmission(newAnalysisAdmission(maxAnalyses))
}

func routesWithAdmission(gate *analysisAdmission) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/analyze", func(w http.ResponseWriter, r *http.Request) {
		api(gate, w, r)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(405)
			return
		}
		io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if !gate.ready() {
			http.Error(w, "draining", http.StatusServiceUnavailable)
			return
		}
		io.WriteString(w, "ready\n")
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", 405)
			return
		}
		files := map[string]string{"/": "index.html", "/app.js": "app.js", "/style.css": "style.css"}
		types := map[string]string{"/": "text/html; charset=utf-8", "/app.js": "text/javascript; charset=utf-8", "/style.css": "text/css; charset=utf-8"}
		name, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		b, err := assets.ReadFile("web/" + name)
		if err != nil {
			http.Error(w, "unavailable", 500)
			return
		}
		w.Header().Set("Content-Type", types[r.URL.Path])
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		if r.Method == http.MethodGet {
			_, _ = w.Write(b)
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}
