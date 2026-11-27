package support

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

func promResp(v string) map[string]interface{} { return promRespAt(1.0, v) }

// promRespAt builds an instant-query response evaluated at ts.
func promRespAt(ts float64, v string) map[string]interface{} {
	return map[string]interface{}{
		"data": map[string]interface{}{
			"result": []interface{}{
				map[string]interface{}{"value": []interface{}{ts, v}},
			},
		},
	}
}

// promMatrix builds a range-selector response whose last raw point was scraped
// at ts with value v (preceded by an older point).
func promMatrix(ts float64, v string) map[string]interface{} {
	return map[string]interface{}{
		"data": map[string]interface{}{
			"result": []interface{}{
				map[string]interface{}{"values": []interface{}{
					[]interface{}{ts - 30, "0"},
					[]interface{}{ts, v},
				}},
			},
		},
	}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestParsePrometheusValue(t *testing.T) {
	v, err := ParsePrometheusValue(promResp("42.5"))
	if err != nil || v != 42.5 {
		t.Fatalf("got %v, %v", v, err)
	}
	ts, v, err := ParsePrometheusLastSample(promMatrix(1732700000.123, "7"))
	if err != nil || ts != 1732700000.123 || v != 7 {
		t.Fatalf("last sample: got %v %v %v", ts, v, err)
	}
	badMatrix := []map[string]interface{}{
		{},
		promResp("1"), // instant vector, no values
		{"data": map[string]interface{}{"result": []interface{}{map[string]interface{}{"values": []interface{}{}}}}},
		{"data": map[string]interface{}{"result": []interface{}{map[string]interface{}{"values": []interface{}{"x"}}}}},
	}
	for i, b := range badMatrix {
		if _, _, err := ParsePrometheusLastSample(b); err == nil {
			t.Errorf("matrix case %d: expected error", i)
		}
	}
	bad := []map[string]interface{}{
		{},
		{"data": map[string]interface{}{}},
		{"data": map[string]interface{}{"result": []interface{}{}}},
		{"data": map[string]interface{}{"result": []interface{}{map[string]interface{}{"value": []interface{}{1.0}}}}},
		promResp("notafloat"),
		{"data": map[string]interface{}{"result": []interface{}{map[string]interface{}{"value": []interface{}{"1.0", "2"}}}}},
	}
	for i, b := range bad {
		if _, err := ParsePrometheusValue(b); err == nil {
			t.Errorf("case %d: expected error", i)
		}
	}
}

func TestParseAdmTopRejectsMalformed(t *testing.T) {
	c, m, err := ParseAdmTop("pod collector 123m 100Mi\n", "collector")
	if err != nil || !near(c, 0.123) || m != 104857600 {
		t.Fatalf("good line: %v %v %v", c, m, err)
	}
	c, m, err = ParseAdmTop("pod other 1m 1Mi\npod collector 2 1Gi", "collector")
	if err != nil || c != 2 || m != 1073741824 {
		t.Fatalf("multi line: %v %v %v", c, m, err)
	}
	for name, out := range map[string]string{
		"server error": "Error from server (NotFound): pods \"x\" not found",
		"short line":   "pod collector 123m",
		"other":        "pod other 123m 100Mi",
		"empty":        "",
		"bad cpu":      "pod collector abc 100Mi",
		"bad mem":      "pod collector 1m 100Zi",
	} {
		if _, _, err := ParseAdmTop(out, "collector"); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestParseCPUCores(t *testing.T) {
	for in, want := range map[string]float64{"123m": 0.123, "2": 2, "0": 0, "0m": 0, "1500m": 1.5} {
		got, err := ParseCPUCores(in)
		if err != nil || !near(got, want) {
			t.Errorf("%q: got %v, %v want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "m", "abc", "12x", "-1"} {
		if _, err := ParseCPUCores(in); err == nil {
			t.Errorf("%q: expected error", in)
		}
	}
}

func TestParseMemoryBytes(t *testing.T) {
	for in, want := range map[string]float64{
		"100Mi": 104857600, "1Gi": 1073741824, "500Ki": 512000, "0": 0, "1234": 1234, "0Mi": 0,
	} {
		got, err := ParseMemoryBytes(in)
		if err != nil || got != want {
			t.Errorf("%q: got %v, %v want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "Mi", "abc", "10Zi", "-5Mi"} {
		if _, err := ParseMemoryBytes(in); err == nil {
			t.Errorf("%q: expected error", in)
		}
	}
}

func TestSamplerReduces(t *testing.T) {
	var mu sync.Mutex
	i := 0
	cores := []float64{1, 3, 2}
	mem := []float64{10, 20, 60}
	fetch := func() (float64, float64, error) {
		mu.Lock()
		defer mu.Unlock()
		if i >= len(cores) {
			return 0, 0, errors.New("done") // failed fetches are skipped
		}
		i++
		return cores[i-1], mem[i-1], nil
	}
	s := NewSampler(time.Millisecond, fetch).WithSource(func() string { return "fake" })
	s.Start()
	time.Sleep(50 * time.Millisecond)
	st := s.Stop()
	if st.Samples != 3 || st.PeakCores != 3 || st.PeakBytes != 60 || !near(st.MeanCores, 2) || !near(st.MeanBytes, 30) || st.Source != "fake" {
		t.Fatalf("unexpected stats: %+v", st)
	}
}

func TestSamplerDefaults(t *testing.T) {
	s := NewSampler(0, func() (float64, float64, error) { return 0, 0, errors.New("x") })
	s.Start()
	st := s.Stop()
	if st.Samples != 0 || st.Source != "unknown" {
		t.Fatalf("unexpected stats: %+v", st)
	}
}

func TestAutoFetcherFallsBackPerSample(t *testing.T) {
	origP, origA := promQuery, admTopRun
	defer func() { promQuery, admTopRun = origP, origA }()

	promUp := false
	promTS, promCPU := 100.0, 10.0
	promCalls, admCalls := 0, 0
	promQuery = func(q string) (map[string]interface{}, error) {
		promCalls++
		if !promUp {
			return nil, errors.New("prom down")
		}
		if strings.Contains(q, "container_cpu_usage_seconds_total") {
			return promMatrix(promTS, fmt.Sprint(promCPU)), nil
		}
		return promRespAt(promTS, "2048"), nil
	}
	admTopRun = func(ns, pod string) (string, error) {
		admCalls++
		return fmt.Sprintf("%s collector 250m 2Mi", pod), nil
	}
	f := NewAutoFetcher("ns", "pod", "collector")
	if f.Source() != "unknown" {
		t.Fatalf("initial source %q", f.Source())
	}

	// 1. prometheus errors: this sample alone is served by adm top.
	c, m, err := f.Fetch()
	if err != nil || !near(c, 0.25) || m != 2*1024*1024 || f.Source() != "oc-adm-top" {
		t.Fatalf("sample 1: %v %v %v source=%s", c, m, err, f.Source())
	}

	// 2. prometheus recovers: first point is only a baseline -> skipped, no adm top.
	promUp = true
	admBefore := admCalls
	if _, _, err := f.Fetch(); !errors.Is(err, ErrSampleSkipped) || admCalls != admBefore {
		t.Fatalf("sample 2: want ErrSampleSkipped without fallback, got %v (adm calls %d->%d)", err, admBefore, admCalls)
	}

	// 3. advancing point: served by prometheus.
	promTS, promCPU = 110, 15
	c, m, err = f.Fetch()
	if err != nil || !near(c, 0.5) || m != 2048 || f.Source() != "prometheus" || admCalls != admBefore {
		t.Fatalf("sample 3: %v %v %v source=%s", c, m, err, f.Source())
	}

	// 4. prometheus errors again: prometheus is still tried, adm top serves.
	promUp = false
	promBefore := promCalls
	c, _, err = f.Fetch()
	if err != nil || !near(c, 0.25) || f.Source() != "oc-adm-top" || promCalls == promBefore {
		t.Fatalf("sample 4: %v %v source=%s promCalls %d->%d", c, err, f.Source(), promBefore, promCalls)
	}

	// 5. both backends down: error naming both, source unchanged.
	admTopRun = func(string, string) (string, error) { return "", errors.New("adm down") }
	if _, _, err := f.Fetch(); err == nil || !strings.Contains(err.Error(), "prom down") || !strings.Contains(err.Error(), "adm down") {
		t.Fatalf("sample 5: want combined error, got %v", err)
	}
	if f.Source() != "oc-adm-top" {
		t.Fatalf("source after failed sample: %q", f.Source())
	}
}

func TestPrometheusFetcherUsesSampleTimestamps(t *testing.T) {
	orig := promQuery
	defer func() { promQuery = orig }()
	ts, cpu := 100.0, 10.0
	var queries []string
	promQuery = func(q string) (map[string]interface{}, error) {
		queries = append(queries, q)
		if strings.Contains(q, "container_cpu_usage_seconds_total") {
			return promMatrix(ts, fmt.Sprint(cpu)), nil
		}
		// instant-query timestamps are evaluation times and must be ignored
		return promRespAt(float64(time.Now().UnixNano()), "2048"), nil
	}
	f := NewPrometheusFetcher("ns", "pod", "c")
	steps := []struct {
		name    string
		ts, cpu float64
		skipped bool
		cores   float64
	}{
		{"first sample has no baseline", 100, 10, true, 0},
		{"unchanged timestamp", 100, 10, true, 0},
		{"advancing timestamp", 115, 13, false, 0.2},
		{"not re-scraped yet", 115, 13, true, 0},
		{"advancing again", 145, 19, false, 0.2},
		{"counter reset", 160, 1, true, 0},
		{"after reset", 175, 4, false, 0.2},
	}
	for _, st := range steps {
		ts, cpu = st.ts, st.cpu
		c, m, err := f()
		if st.skipped {
			if !errors.Is(err, ErrSampleSkipped) {
				t.Fatalf("%s: want ErrSampleSkipped, got %v %v %v", st.name, c, m, err)
			}
			continue
		}
		if err != nil || !near(c, st.cores) || m != 2048 {
			t.Fatalf("%s: got %v %v %v, want %v cores", st.name, c, m, err, st.cores)
		}
	}
	if !strings.Contains(queries[0], `container_cpu_usage_seconds_total{namespace="ns",pod="pod",container="c"}[2m]`) {
		t.Fatalf("cpu query must be a range selector over the collector series: %s", queries[0])
	}
}

func TestWaitForMetrics(t *testing.T) {
	old := metricsPollInterval
	metricsPollInterval = time.Millisecond
	defer func() { metricsPollInterval = old }()

	calls := 0
	fetch := func() (float64, float64, error) {
		calls++
		if calls < 3 {
			return 0, 0, ErrSampleSkipped
		}
		return 0.1, 1, nil
	}
	if err := WaitForMetrics(fetch, time.Second); err != nil || calls != 3 {
		t.Fatalf("got %v after %d calls; want nil after 3", err, calls)
	}

	err := WaitForMetrics(func() (float64, float64, error) { return 0, 0, errors.New("no series") }, 20*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "no series") {
		t.Fatalf("want timeout error carrying the last fetch error, got %v", err)
	}
}
