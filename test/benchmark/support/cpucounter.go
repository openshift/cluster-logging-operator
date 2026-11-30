package support

import (
	"fmt"
	"time"
)

// CPUSecondsUnavailable is the RungResult.CPUSeconds recorded when the
// collector's CPU counter could not be read at both ends of a rung. Curve fits
// and medians skip it.
const CPUSecondsUnavailable float64 = -1

// CPUCounterTimeout bounds the wait for a scrape of the counter after the
// receiver drained. kubelet scrapes are about 30s apart and reach thanos a
// little later.
const CPUCounterTimeout = 3 * time.Minute

// cpuCounterPollInterval is how often the counter is re-read: while retrying
// the start reading, and while waiting for a scrape at or after the end time.
// cpuCounterStartTimeout bounds the start-reading retries. Both are injectable
// for tests.
var (
	cpuCounterPollInterval = 5 * time.Second
	cpuCounterStartTimeout = 2 * time.Minute
)

// CounterReading is one scraped value of a cumulative CPU counter: Seconds of
// CPU used so far, scraped at TS (unix seconds).
type CounterReading struct {
	TS      float64
	Seconds float64
}

// CPUCounter measures the total CPU a container uses over a rung, from the
// cAdvisor container_cpu_usage_seconds_total counter.
//
// This replaces averaging CPU over the emission window. When the collector
// falls behind, part of its work happens after the loaders stop. A
// window average misses that work and drops as the lag grows, even though
// the total work is unchanged. The counter delta counts all of it.
type CPUCounter struct {
	read     func() (CounterReading, error)
	start    CounterReading
	startErr error
}

// StartCPUCounter reads the counter for the container now, retrying transient
// failures. Call it after collector metrics are available and before the
// loaders are released, while the collector is idle.
func StartCPUCounter(namespace, pod, container string) *CPUCounter {
	return newCPUCounter(newPrometheusCPUCounterReader(namespace, pod, container))
}

// newCPUCounter takes the start reading, retrying for up to
// cpuCounterStartTimeout: the loaders are still gated, so waiting costs
// nothing, while a single transient thanos timeout would otherwise lose the
// rung's measurement.
func newCPUCounter(read func() (CounterReading, error)) *CPUCounter {
	c := &CPUCounter{read: read}
	deadline := time.Now().Add(cpuCounterStartTimeout)
	for {
		c.start, c.startErr = read()
		if c.startErr == nil || time.Now().After(deadline) {
			return c
		}
		time.Sleep(cpuCounterPollInterval)
	}
}

// SecondsUntil waits up to timeout for a scrape taken at or after end, and
// returns the counter's growth since the start reading. Pass the time the
// receiver finished draining as end. It returns CPUSecondsUnavailable and an
// error when the start reading failed, no such scrape arrives in time, or the
// counter reset. Transient read errors while waiting are tolerated.
func (c *CPUCounter) SecondsUntil(end time.Time, timeout time.Duration) (float64, error) {
	if c.startErr != nil {
		return CPUSecondsUnavailable, fmt.Errorf("reading the cpu counter at release: %w", c.startErr)
	}
	endTS := float64(end.UnixNano()) / 1e9
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		r, err := c.read()
		if err == nil && r.TS >= endTS {
			if r.Seconds < c.start.Seconds {
				return CPUSecondsUnavailable, fmt.Errorf("cpu counter reset: %.3f at release, %.3f at end", c.start.Seconds, r.Seconds)
			}
			return r.Seconds - c.start.Seconds, nil
		}
		if err != nil {
			lastErr = err
		}
		if time.Now().After(deadline) {
			if lastErr != nil {
				return CPUSecondsUnavailable, fmt.Errorf("no scrape of the cpu counter at or after %s within %s (last error: %v)", end.Format(time.RFC3339), timeout, lastErr)
			}
			return CPUSecondsUnavailable, fmt.Errorf("no scrape of the cpu counter at or after %s within %s", end.Format(time.RFC3339), timeout)
		}
		time.Sleep(cpuCounterPollInterval)
	}
}

// newPrometheusCPUCounterReader reads the last scraped point of the
// container's cumulative CPU counter. It uses a range selector so the returned
// timestamp is the scrape time, not the query evaluation time.
func newPrometheusCPUCounterReader(namespace, pod, container string) func() (CounterReading, error) {
	sel := fmt.Sprintf(`{namespace=%q,pod=%q,container=%q}`, namespace, pod, container)
	return func() (CounterReading, error) {
		resp, err := promQuery("container_cpu_usage_seconds_total" + sel + "[" + cpuLookback + "]")
		if err != nil {
			return CounterReading{}, err
		}
		ts, v, err := ParsePrometheusLastSample(resp)
		if err != nil {
			return CounterReading{}, err
		}
		return CounterReading{TS: ts, Seconds: v}, nil
	}
}
