package support

import (
	"bufio"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// CPUSecondsUnavailable is recorded for RungResult.CPUSeconds and
// CPUGigacycles when the collector's CPU could not be measured. Curve fits
// and medians skip it.
const CPUSecondsUnavailable float64 = -1

// CPUMHzUnavailable is recorded for RungResult.CPUMHz when the node's clock
// speed could not be read during the rung.
const CPUMHzUnavailable float64 = -1

// CPUResolveTimeout bounds the retries when a rung's CPU is read from
// Prometheus history right after it drains. ResolveMissingCPU retries again at
// the end of a suite.
const CPUResolveTimeout = 5 * time.Minute

const (
	// cpuStartLookback is how far before loader release to look for the last
	// scrape of the counter. It covers the whole deploy-to-release window.
	cpuStartLookback = 10 * time.Minute
	// cpuEndWindow is how long after the drain to look for the first scrape.
	// kubelet scrapes are about 30s apart.
	cpuEndWindow = 2 * time.Minute
)

// cpuResolvePollInterval is how often MeasureCPUSeconds retries. Injectable
// for tests.
var cpuResolvePollInterval = 10 * time.Second

// CounterReading is one scraped value of a cumulative CPU counter: Seconds of
// CPU used so far, scraped at TS (unix seconds).
type CounterReading struct {
	TS      float64
	Seconds float64
}

// CPUHistory returns the raw scraped samples of a container's cumulative CPU
// counter in the window (at-window, at].
type CPUHistory func(at time.Time, window time.Duration) ([]CounterReading, error)

// PrometheusCPUHistory reads the cAdvisor container_cpu_usage_seconds_total
// counter from Prometheus history. It uses the PromQL @ modifier, so the
// samples come from the past and a query that fails can simply be retried:
// Prometheus keeps scraping even when thanos is unreachable from the test
// host.
func PrometheusCPUHistory(namespace, pod, container string) CPUHistory {
	sel := fmt.Sprintf(`{namespace=%q,pod=%q,container=%q}`, namespace, pod, container)
	return func(at time.Time, window time.Duration) ([]CounterReading, error) {
		q := fmt.Sprintf("container_cpu_usage_seconds_total%s[%ds] @ %.3f",
			sel, int(window.Seconds()), float64(at.UnixNano())/1e9)
		resp, err := promQuery(q)
		if err != nil {
			return nil, err
		}
		return ParsePrometheusSamples(resp)
	}
}

// ParsePrometheusSamples extracts every point of data.result[0].values (a
// range vector) as counter readings.
func ParsePrometheusSamples(resp map[string]interface{}) ([]CounterReading, error) {
	first, err := firstPrometheusResult(resp)
	if err != nil {
		return nil, err
	}
	values, ok := first["values"].([]interface{})
	if !ok || len(values) == 0 {
		return nil, errors.New("prometheus result has no values")
	}
	out := make([]CounterReading, 0, len(values))
	for _, v := range values {
		point, ok := v.([]interface{})
		if !ok {
			return nil, fmt.Errorf("prometheus value %v is not a point", v)
		}
		ts, val, err := parsePrometheusPoint(point)
		if err != nil {
			return nil, err
		}
		out = append(out, CounterReading{TS: ts, Seconds: val})
	}
	return out, nil
}

// MeasureCPUSeconds returns the collector's total CPU between loader release
// and the receiver's drain: the counter growth from the last scrape at or
// before released to the first scrape at or after drained.
//
// This counts work the collector does after the loaders stop, which a mean
// over the emission window misses whenever the collector lags.
//
// Failed queries and a missing post-drain scrape are retried until timeout.
// The data is history, so it is still there when a retry succeeds. It returns
// CPUSecondsUnavailable and an error when the rung has no timestamps, nothing
// was scraped before release, the counter reset, or timeout elapses.
func MeasureCPUSeconds(history CPUHistory, released, drained time.Time, timeout time.Duration) (float64, error) {
	if released.IsZero() || drained.IsZero() {
		return CPUSecondsUnavailable, errors.New("rung has no release/drain timestamps")
	}
	deadline := time.Now().Add(timeout)
	for {
		v, retry, err := measureCPUOnce(history, released, drained)
		if err == nil {
			return v, nil
		}
		if !retry || time.Now().After(deadline) {
			return CPUSecondsUnavailable, err
		}
		time.Sleep(cpuResolvePollInterval)
	}
}

func measureCPUOnce(history CPUHistory, released, drained time.Time) (cpuSeconds float64, retry bool, err error) {
	relTS := float64(released.UnixNano()) / 1e9
	before, err := history(released, cpuStartLookback)
	if err != nil {
		return 0, true, fmt.Errorf("reading the cpu counter before release: %w", err)
	}
	var start *CounterReading
	for i := range before {
		if before[i].TS <= relTS {
			start = &before[i]
		}
	}
	if start == nil {
		return 0, false, fmt.Errorf("no scrape of the cpu counter in the %s before release", cpuStartLookback)
	}

	// Look from just before the drain to cpuEndWindow after it, never past now.
	drTS := float64(drained.UnixNano()) / 1e9
	at := drained.Add(cpuEndWindow)
	if now := time.Now(); at.After(now) {
		at = now
	}
	window := at.Sub(drained) + 30*time.Second
	after, err := history(at, window)
	if err != nil {
		return 0, true, fmt.Errorf("reading the cpu counter after the drain: %w", err)
	}
	var end *CounterReading
	for i := range after {
		if after[i].TS >= drTS {
			end = &after[i]
			break
		}
	}
	if end == nil {
		return 0, true, fmt.Errorf("no scrape of the cpu counter after the drain at %s yet", drained.Format(time.RFC3339))
	}
	if end.Seconds < start.Seconds {
		return 0, false, fmt.Errorf("cpu counter reset: %.3f before release, %.3f after the drain", start.Seconds, end.Seconds)
	}
	return end.Seconds - start.Seconds, false, nil
}

// ResolveMissingCPU retries MeasureCPUSeconds for every rung whose CPU is
// unavailable but has timestamps, and recomputes its gigacycles. Call it at
// the end of a suite: a thanos outage that outlasted the per-rung retries has
// usually cleared by then. It returns one error per rung still unresolved.
func ResolveMissingCPU(rungs []RungResult, timeout time.Duration, historyFor func(namespace, pod string) CPUHistory) []error {
	var errs []error
	for i := range rungs {
		r := &rungs[i]
		if r.CPUSeconds >= 0 || r.ReleasedAt.IsZero() {
			continue
		}
		v, err := MeasureCPUSeconds(historyFor(r.Namespace, r.Pod), r.ReleasedAt, r.DrainedAt, timeout)
		if err != nil {
			errs = append(errs, fmt.Errorf("cpu for %d loaders at %d lps (namespace %s): %w", r.Loaders, r.Rate, r.Namespace, err))
			continue
		}
		r.CPUSeconds = v
		r.CPUGigacycles = Gigacycles(v, r.CPUMHz)
	}
	return errs
}

// ParseCPUMHz averages the "cpu MHz" lines of /proc/cpuinfo.
func ParseCPUMHz(cpuinfo string) (float64, error) {
	var sum float64
	n := 0
	sc := bufio.NewScanner(strings.NewReader(cpuinfo))
	for sc.Scan() {
		name, value, ok := strings.Cut(sc.Text(), ":")
		if !ok || strings.TrimSpace(name) != "cpu MHz" {
			continue
		}
		mhz, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if err != nil {
			return 0, fmt.Errorf("parsing cpu MHz %q: %w", value, err)
		}
		sum += mhz
		n++
	}
	if n == 0 {
		return 0, errors.New("no cpu MHz lines in /proc/cpuinfo")
	}
	return sum / float64(n), nil
}

// SampleCPUMHz reads the node's clock speed every interval across window and
// returns the mean of the readings that parsed, or CPUMHzUnavailable. It
// always takes the full window, so it can stand in for sleeping through a
// rung's emission window.
//
// The clock is recorded because nodes of the same instance type can run at
// different turbo frequencies, and the same work then costs a different
// number of CPU-seconds.
func SampleCPUMHz(read func() (string, error), window, interval time.Duration) float64 {
	end := time.Now().Add(window)
	var sum float64
	n := 0
	for {
		if out, err := read(); err == nil {
			if mhz, err := ParseCPUMHz(out); err == nil {
				sum += mhz
				n++
			}
		}
		remaining := time.Until(end)
		if remaining <= 0 {
			break
		}
		time.Sleep(min(interval, remaining))
		if time.Until(end) <= 0 {
			break
		}
	}
	if n == 0 {
		return CPUMHzUnavailable
	}
	return sum / float64(n)
}

// Gigacycles is the CPU work in billions of cycles: cpuSeconds x GHz. It
// compares across nodes running at different clock speeds, where CPU-seconds
// do not. Unavailable when either input is.
func Gigacycles(cpuSeconds, mhz float64) float64 {
	if cpuSeconds < 0 || mhz <= 0 {
		return CPUSecondsUnavailable
	}
	return cpuSeconds * mhz / 1000
}
