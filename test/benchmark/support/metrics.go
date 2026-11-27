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

	// promFailuresBeforeFallback is the number of consecutive prometheus errors
	// after which the auto fetcher switches to `oc adm top` permanently.
	promFailuresBeforeFallback = 3
)

// promQuery runs a single instant PromQL query. Injectable for tests. The
// prometheus fetcher issues two queries per sample (cpu counter, memory gauge).
var promQuery = prometheus.Query

// admTopRun returns the raw output of `oc adm top pod <pod> --containers
// --no-headers`. Injectable for tests.
var admTopRun = func(namespace, pod string) (string, error) {
	return oc.AdmTop(namespace, pod).NoHeaders().ForContainers().Run()
}

// Fetcher returns one instantaneous reading of CPU (cores) and memory (bytes).
type Fetcher func() (cores float64, memBytes float64, err error)

// ParsePrometheusValue extracts data.result[0].value[1] as a float.
func ParsePrometheusValue(resp map[string]interface{}) (float64, error) {
	data, ok := resp["data"].(map[string]interface{})
	if !ok {
		return 0, errors.New("prometheus response missing data")
	}
	results, ok := data["result"].([]interface{})
	if !ok || len(results) == 0 {
		return 0, errors.New("prometheus response has no results")
	}
	first, ok := results[0].(map[string]interface{})
	if !ok {
		return 0, errors.New("prometheus result is malformed")
	}
	value, ok := first["value"].([]interface{})
	if !ok || len(value) < 2 {
		return 0, errors.New("prometheus result has no value")
	}
	s, ok := value[1].(string)
	if !ok {
		return 0, fmt.Errorf("prometheus value %v is not a string", value[1])
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("parsing prometheus value %q: %w", s, err)
	}
	return f, nil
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
// container_cpu_usage_seconds_total counter as delta/interval between calls
// (0 on the first call or after a counter reset).
func NewPrometheusFetcher(namespace, pod, container string) Fetcher {
	sel := fmt.Sprintf(`{namespace=%q,pod=%q,container=%q}`, namespace, pod, container)
	var (
		mu       sync.Mutex
		lastVal  float64
		lastTime time.Time
	)
	return func() (float64, float64, error) {
		cpuResp, err := promQuery("container_cpu_usage_seconds_total" + sel)
		if err != nil {
			return 0, 0, err
		}
		total, err := ParsePrometheusValue(cpuResp)
		if err != nil {
			return 0, 0, err
		}
		now := time.Now()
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
		cores := 0.0
		if !lastTime.IsZero() && total >= lastVal {
			if dt := now.Sub(lastTime).Seconds(); dt > 0 {
				cores = (total - lastVal) / dt
			}
		}
		lastVal, lastTime = total, now
		return cores, mem, nil
	}
}

// AutoFetcher uses prometheus until it fails 3 consecutive times, then `oc adm
// top` permanently.
type AutoFetcher struct {
	prom, adm Fetcher

	mu       sync.Mutex
	failures int
	fallback bool
}

// NewAutoFetcher creates an AutoFetcher. Use Fetch as a Fetcher.
func NewAutoFetcher(namespace, pod, container string) *AutoFetcher {
	return &AutoFetcher{
		prom: NewPrometheusFetcher(namespace, pod, container),
		adm:  NewAdmTopFetcher(namespace, pod, container),
	}
}

// Fetch returns one reading; on the call that trips the fallback it is served
// from `oc adm top`.
func (a *AutoFetcher) Fetch() (float64, float64, error) {
	a.mu.Lock()
	if !a.fallback {
		a.mu.Unlock()
		cores, mem, err := a.prom()
		a.mu.Lock()
		if err == nil {
			a.failures = 0
			a.mu.Unlock()
			return cores, mem, nil
		}
		a.failures++
		if a.failures < promFailuresBeforeFallback {
			a.mu.Unlock()
			return 0, 0, err
		}
		a.fallback = true
	}
	a.mu.Unlock()
	return a.adm()
}

// Source reports the backend currently in use.
func (a *AutoFetcher) Source() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fallback {
		return sourceAdmTop
	}
	return sourcePrometheus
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
	st := ResourceStats{Samples: s.samples, PeakCores: s.peakCores, PeakBytes: s.peakBytes, Source: "unknown"}
	if s.samples > 0 {
		st.MeanCores = s.sumCores / float64(s.samples)
		st.MeanBytes = s.sumBytes / float64(s.samples)
	}
	if s.source != nil {
		st.Source = s.source()
	}
	return st
}
