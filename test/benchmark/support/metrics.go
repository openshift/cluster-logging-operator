package support

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/openshift/cluster-logging-operator/test/helpers/oc"
	"github.com/openshift/cluster-logging-operator/test/helpers/prometheus"
)

const (
	sourcePrometheus = "prometheus"
	sourceAdmTop     = "oc-adm-top"
	sourceUnknown    = "unknown"
)

// cpuLookback is the range selector window used to fetch the latest raw CPU
// counter point; it must exceed the kubelet/cAdvisor scrape interval (15-30s).
const cpuLookback = "2m"

// ErrSampleSkipped is returned by the prometheus fetcher when the backend is
// healthy but has no new data point to derive a CPU rate from (no baseline
// yet, or the counter has not been re-scraped since the previous sample). The
// AutoFetcher passes it through without falling back and the Sampler drops it.
var ErrSampleSkipped = errors.New("metrics sample skipped: no new data point")

// promQuery runs a single instant PromQL query. Injectable for tests. The
// prometheus fetcher issues two queries per sample (cpu counter as a range
// selector, memory gauge).
var promQuery = prometheus.Query

// admTopRun returns the raw output of `oc adm top pod <pod> --containers
// --no-headers`. Injectable for tests.
var admTopRun = func(namespace, pod string) (string, error) {
	return oc.AdmTop(namespace, pod).NoHeaders().ForContainers().Run()
}

// Fetcher returns one instantaneous reading of CPU (cores) and memory (bytes).
type Fetcher func() (cores float64, memBytes float64, err error)

// ParsePrometheusValue extracts data.result[0].value[1] (an instant vector)
// as a float.
func ParsePrometheusValue(resp map[string]interface{}) (float64, error) {
	first, err := firstPrometheusResult(resp)
	if err != nil {
		return 0, err
	}
	value, ok := first["value"].([]interface{})
	if !ok {
		return 0, errors.New("prometheus result has no value")
	}
	_, v, err := parsePrometheusPoint(value)
	return v, err
}

// ParsePrometheusLastSample extracts the last point of data.result[0].values
// (a range-vector selector such as metric{...}[2m]) as (timestamp seconds,
// value). Unlike an instant query's value[0], which is the query evaluation
// time, these timestamps are the samples' own scrape times.
func ParsePrometheusLastSample(resp map[string]interface{}) (ts float64, val float64, err error) {
	first, err := firstPrometheusResult(resp)
	if err != nil {
		return 0, 0, err
	}
	values, ok := first["values"].([]interface{})
	if !ok || len(values) == 0 {
		return 0, 0, errors.New("prometheus result has no values")
	}
	point, ok := values[len(values)-1].([]interface{})
	if !ok {
		return 0, 0, errors.New("prometheus sample is malformed")
	}
	return parsePrometheusPoint(point)
}

func firstPrometheusResult(resp map[string]interface{}) (map[string]interface{}, error) {
	data, ok := resp["data"].(map[string]interface{})
	if !ok {
		return nil, errors.New("prometheus response missing data")
	}
	results, ok := data["result"].([]interface{})
	if !ok || len(results) == 0 {
		return nil, errors.New("prometheus response has no results")
	}
	first, ok := results[0].(map[string]interface{})
	if !ok {
		return nil, errors.New("prometheus result is malformed")
	}
	return first, nil
}

// parsePrometheusPoint parses a [<unix seconds>, "<value>"] pair.
func parsePrometheusPoint(point []interface{}) (ts float64, val float64, err error) {
	if len(point) < 2 {
		return 0, 0, errors.New("prometheus result has no value")
	}
	ts, ok := point[0].(float64)
	if !ok {
		return 0, 0, fmt.Errorf("prometheus timestamp %v is not a number", point[0])
	}
	s, ok := point[1].(string)
	if !ok {
		return 0, 0, fmt.Errorf("prometheus value %v is not a string", point[1])
	}
	val, err = strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("parsing prometheus value %q: %w", s, err)
	}
	return ts, val, nil
}

// ParseAdmTop finds the line for container in `oc adm top --containers
// --no-headers` output (POD CONTAINER CPU MEM).
func ParseAdmTop(output, container string) (cores float64, memBytes float64, err error) {
	if strings.Contains(output, "Error from server") {
		return 0, 0, fmt.Errorf("oc adm top failed: %s", strings.TrimSpace(output))
	}
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 4 || fields[1] != container {
			continue
		}
		if cores, err = ParseCPUCores(fields[2]); err != nil {
			return 0, 0, err
		}
		if memBytes, err = ParseMemoryBytes(fields[3]); err != nil {
			return 0, 0, err
		}
		return cores, memBytes, nil
	}
	return 0, 0, fmt.Errorf("no metrics for container %q in oc adm top output", container)
}

// ParseCPUCores parses "123m" (millicores) or "2" (cores).
func ParseCPUCores(s string) (float64, error) {
	num, scale := s, 1.0
	if strings.HasSuffix(s, "m") {
		num, scale = strings.TrimSuffix(s, "m"), 0.001
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("invalid cpu quantity %q", s)
	}
	return f * scale, nil
}

// ParseMemoryBytes parses "100Mi", "1Gi", "500Ki" or a bare byte count.
func ParseMemoryBytes(s string) (float64, error) {
	num, scale := s, 1.0
	for suffix, mult := range map[string]float64{"Ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30} {
		if strings.HasSuffix(s, suffix) {
			num, scale = strings.TrimSuffix(s, suffix), mult
			break
		}
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("invalid memory quantity %q", s)
	}
	return f * scale, nil
}

// NewAdmTopFetcher samples via `oc adm top`.
func NewAdmTopFetcher(namespace, pod, container string) Fetcher {
	return func() (float64, float64, error) {
		out, err := admTopRun(namespace, pod)
		if err != nil {
			return 0, 0, fmt.Errorf("oc adm top: %w", err)
		}
		return ParseAdmTop(out, container)
	}
}

// NewPrometheusFetcher samples via thanos-querier. CPU is derived from the
// container_cpu_usage_seconds_total counter as delta/dt between consecutive
// samples, where dt comes from the samples' own scrape timestamps: the counter
// is read with a range selector ([cpuLookback]) and its last raw point used,
// because an instant query's timestamp is the evaluation time, which always
// advances even when the counter has not been re-scraped.
// The counter only moves when the kubelet is scraped, so a sample whose
// timestamp has not advanced carries no new information; it, the first sample
// (no baseline) and a counter reset all return ErrSampleSkipped.
func NewPrometheusFetcher(namespace, pod, container string) Fetcher {
	sel := fmt.Sprintf(`{namespace=%q,pod=%q,container=%q}`, namespace, pod, container)
	var (
		mu      sync.Mutex
		have    bool
		lastVal float64
		lastTS  float64
	)
	return func() (float64, float64, error) {
		cpuResp, err := promQuery("container_cpu_usage_seconds_total" + sel + "[" + cpuLookback + "]")
		if err != nil {
			return 0, 0, err
		}
		ts, total, err := ParsePrometheusLastSample(cpuResp)
		if err != nil {
			return 0, 0, err
		}
		memResp, err := promQuery("container_memory_working_set_bytes" + sel)
		if err != nil {
			return 0, 0, err
		}
		mem, err := ParsePrometheusValue(memResp)
		if err != nil {
			return 0, 0, err
		}
		mu.Lock()
		defer mu.Unlock()
		if have && ts == lastTS {
			return 0, 0, ErrSampleSkipped // not re-scraped since the last sample
		}
		prevVal, prevTS, hadBaseline := lastVal, lastTS, have
		lastVal, lastTS, have = total, ts, true
		if !hadBaseline || ts < prevTS || total < prevVal {
			return 0, 0, ErrSampleSkipped // no baseline, or counter/series reset
		}
		return (total - prevVal) / (ts - prevTS), mem, nil
	}
}

// AutoFetcher tries prometheus on every sample and, when that errors, serves
// that one sample from `oc adm top`. Prometheus is never abandoned: a fresh
// pod's cAdvisor series take 15-30s to reach thanos, so early failures say
// nothing about later samples.
type AutoFetcher struct {
	prom, adm Fetcher

	mu     sync.Mutex
	source string
}

// NewAutoFetcher creates an AutoFetcher. Use Fetch as a Fetcher.
func NewAutoFetcher(namespace, pod, container string) *AutoFetcher {
	return &AutoFetcher{
		prom: NewPrometheusFetcher(namespace, pod, container),
		adm:  NewAdmTopFetcher(namespace, pod, container),
	}
}

// Fetch returns one reading from prometheus, or from `oc adm top` when the
// prometheus query fails. ErrSampleSkipped from prometheus is returned as is
// (prometheus is healthy, there is simply no new point yet).
func (a *AutoFetcher) Fetch() (float64, float64, error) {
	cores, mem, err := a.prom()
	if err == nil {
		a.setSource(sourcePrometheus)
		return cores, mem, nil
	}
	if errors.Is(err, ErrSampleSkipped) {
		return 0, 0, err
	}
	cores, mem, admErr := a.adm()
	if admErr != nil {
		return 0, 0, fmt.Errorf("prometheus: %v; fallback: %w", err, admErr)
	}
	a.setSource(sourceAdmTop)
	return cores, mem, nil
}

func (a *AutoFetcher) setSource(src string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.source = src
}

// Source reports the backend of the last successful sample ("prometheus" or
// "oc-adm-top"), or "unknown" before any sample succeeded.
func (a *AutoFetcher) Source() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.source == "" {
		return sourceUnknown
	}
	return a.source
}

// metricsPollInterval is how often WaitForMetrics retries. Injectable for tests.
var metricsPollInterval = 5 * time.Second

// WaitForMetrics calls fetch every metricsPollInterval until one call succeeds
// or timeout elapses. Suites call it after deploy and before releasing the
// loaders, so the load window never starts before metrics are available. On
// timeout it returns the last fetch error.
func WaitForMetrics(fetch Fetcher, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		_, _, err := fetch()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("no collector metrics after %s: %w", timeout, err)
		}
		time.Sleep(metricsPollInterval)
	}
}

// Sampler polls a Fetcher on an interval and reduces the readings.
type Sampler struct {
	interval time.Duration
	fetch    Fetcher
	source   func() string

	mu                   sync.Mutex
	samples              int
	sumCores, sumBytes   float64
	peakCores, peakBytes float64
	stop                 chan struct{}
	done                 chan struct{}
}

// NewSampler creates a Sampler. A non-positive interval is clamped to 1s.
func NewSampler(interval time.Duration, fetch Fetcher) *Sampler {
	if interval <= 0 { // time.NewTicker panics on <= 0
		interval = time.Second
	}
	return &Sampler{interval: interval, fetch: fetch}
}

// WithSource sets the function that fills ResourceStats.Source at Stop. Call
// before Start.
func (s *Sampler) WithSource(fn func() string) *Sampler {
	s.source = fn
	return s
}

// Start launches the sampling goroutine.
func (s *Sampler) Start() {
	s.stop = make(chan struct{})
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		t := time.NewTicker(s.interval)
		defer t.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-t.C:
				cores, mem, err := s.fetch()
				if err != nil {
					continue
				}
				s.record(cores, mem)
			}
		}
	}()
}

func (s *Sampler) record(cores, mem float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.samples++
	s.sumCores += cores
	s.sumBytes += mem
	if cores > s.peakCores {
		s.peakCores = cores
	}
	if mem > s.peakBytes {
		s.peakBytes = mem
	}
}

// Stop halts sampling and returns the reduced stats.
func (s *Sampler) Stop() ResourceStats {
	if s.stop != nil {
		close(s.stop)
		<-s.done
		s.stop = nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := ResourceStats{Samples: s.samples, PeakCores: s.peakCores, PeakBytes: s.peakBytes, Source: sourceUnknown}
	if s.samples > 0 {
		st.MeanCores = s.sumCores / float64(s.samples)
		st.MeanBytes = s.sumBytes / float64(s.samples)
	}
	if s.source != nil {
		st.Source = s.source()
	}
	return st
}
