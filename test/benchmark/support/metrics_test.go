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

func promResp(v string) map[string]interface{} {
	return map[string]interface{}{
		"data": map[string]interface{}{
			"result": []interface{}{
				map[string]interface{}{"value": []interface{}{1.0, v}},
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
	bad := []map[string]interface{}{
		{},
		{"data": map[string]interface{}{}},
		{"data": map[string]interface{}{"result": []interface{}{}}},
		{"data": map[string]interface{}{"result": []interface{}{map[string]interface{}{"value": []interface{}{1.0}}}}},
		promResp("notafloat"),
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

func TestAutoFetcherFallsBack(t *testing.T) {
	origP, origA := promQuery, admTopRun
	defer func() { promQuery, admTopRun = origP, origA }()
	promCalls := 0
	promQuery = func(string) (map[string]interface{}, error) {
		promCalls++
		return nil, errors.New("prom down")
	}
	admTopRun = func(ns, pod string) (string, error) {
		return fmt.Sprintf("%s collector 250m 2Mi", pod), nil
	}
	f := NewAutoFetcher("ns", "pod", "collector")
	if f.Source() != "prometheus" {
		t.Fatalf("initial source %q", f.Source())
	}
	for i := 0; i < 2; i++ {
		if _, _, err := f.Fetch(); err == nil {
			t.Fatalf("fetch %d: expected error before fallback", i)
		}
	}
	c, m, err := f.Fetch()
	if err != nil || !near(c, 0.25) || m != 2*1024*1024 {
		t.Fatalf("after 3 failures: %v %v %v", c, m, err)
	}
	if f.Source() != "oc-adm-top" {
		t.Fatalf("source %q", f.Source())
	}
	before := promCalls
	if _, _, err := f.Fetch(); err != nil || promCalls != before {
		t.Fatalf("expected permanent adm top; err=%v promCalls %d->%d", err, before, promCalls)
	}
}

func TestPrometheusFetcher(t *testing.T) {
	orig := promQuery
	defer func() { promQuery = orig }()
	cpu := 10.0
	var queries []string
	promQuery = func(q string) (map[string]interface{}, error) {
		queries = append(queries, q)
		if strings.Contains(q, "container_cpu_usage_seconds_total") {
			return promResp(fmt.Sprint(cpu)), nil
		}
		return promResp("2048"), nil
	}
	f := NewPrometheusFetcher("ns", "pod", "c")
	c, m, err := f()
	if err != nil || c != 0 || m != 2048 {
		t.Fatalf("first: %v %v %v", c, m, err)
	}
	time.Sleep(20 * time.Millisecond)
	cpu = 11
	c, _, err = f()
	if err != nil || c <= 0 {
		t.Fatalf("second: %v %v", c, err)
	}
	if !strings.Contains(queries[0], `namespace="ns",pod="pod",container="c"`) {
		t.Fatalf("query labels: %s", queries[0])
	}
}
