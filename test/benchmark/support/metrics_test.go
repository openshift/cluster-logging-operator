package support

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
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

var _ = Describe("Prometheus response parsing", func() {
	It("parses an instant value", func() {
		v, err := ParsePrometheusValue(promResp("42.5"))
		Expect(err).ToNot(HaveOccurred())
		Expect(v).To(Equal(42.5))
	})

	It("parses the last sample of a range response", func() {
		ts, v, err := ParsePrometheusLastSample(promMatrix(1732700000.123, "7"))
		Expect(err).ToNot(HaveOccurred())
		Expect(ts).To(Equal(1732700000.123))
		Expect(v).To(Equal(7.0))
	})

	DescribeTable("rejects a malformed range response",
		func(b map[string]interface{}) {
			_, _, err := ParsePrometheusLastSample(b)
			Expect(err).To(HaveOccurred())
		},
		Entry("empty", map[string]interface{}{}),
		Entry("instant vector, no values", promResp("1")),
		Entry("empty values", map[string]interface{}{"data": map[string]interface{}{"result": []interface{}{map[string]interface{}{"values": []interface{}{}}}}}),
		Entry("non-pair value", map[string]interface{}{"data": map[string]interface{}{"result": []interface{}{map[string]interface{}{"values": []interface{}{"x"}}}}}),
	)

	DescribeTable("rejects a malformed instant response",
		func(b map[string]interface{}) {
			_, err := ParsePrometheusValue(b)
			Expect(err).To(HaveOccurred())
		},
		Entry("empty", map[string]interface{}{}),
		Entry("no result", map[string]interface{}{"data": map[string]interface{}{}}),
		Entry("empty result", map[string]interface{}{"data": map[string]interface{}{"result": []interface{}{}}}),
		Entry("short value", map[string]interface{}{"data": map[string]interface{}{"result": []interface{}{map[string]interface{}{"value": []interface{}{1.0}}}}}),
		Entry("not a float", promResp("notafloat")),
		Entry("non-numeric timestamp", map[string]interface{}{"data": map[string]interface{}{"result": []interface{}{map[string]interface{}{"value": []interface{}{"1.0", "2"}}}}}),
	)
})

var _ = Describe("ParseAdmTop", func() {
	It("parses a good line", func() {
		c, m, err := ParseAdmTop("pod collector 123m 100Mi\n", "collector")
		Expect(err).ToNot(HaveOccurred())
		Expect(c).To(BeNumerically("~", 0.123, 1e-9))
		Expect(m).To(Equal(104857600.0))
	})

	It("selects the matching container among multiple lines", func() {
		c, m, err := ParseAdmTop("pod other 1m 1Mi\npod collector 2 1Gi", "collector")
		Expect(err).ToNot(HaveOccurred())
		Expect(c).To(Equal(2.0))
		Expect(m).To(Equal(1073741824.0))
	})

	DescribeTable("rejects malformed output",
		func(out string) {
			_, _, err := ParseAdmTop(out, "collector")
			Expect(err).To(HaveOccurred())
		},
		Entry("server error", "Error from server (NotFound): pods \"x\" not found"),
		Entry("short line", "pod collector 123m"),
		Entry("other", "pod other 123m 100Mi"),
		Entry("empty", ""),
		Entry("bad cpu", "pod collector abc 100Mi"),
		Entry("bad mem", "pod collector 1m 100Zi"),
	)
})

var _ = Describe("ParseCPUCores", func() {
	DescribeTable("parses valid quantities",
		func(in string, want float64) {
			got, err := ParseCPUCores(in)
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(BeNumerically("~", want, 1e-9))
		},
		Entry("123m", "123m", 0.123),
		Entry("2", "2", 2.0),
		Entry("0", "0", 0.0),
		Entry("0m", "0m", 0.0),
		Entry("1500m", "1500m", 1.5),
	)

	DescribeTable("rejects invalid quantities",
		func(in string) {
			_, err := ParseCPUCores(in)
			Expect(err).To(HaveOccurred())
		},
		Entry("empty", ""),
		Entry("m", "m"),
		Entry("abc", "abc"),
		Entry("12x", "12x"),
		Entry("-1", "-1"),
	)
})

var _ = Describe("ParseMemoryBytes", func() {
	DescribeTable("parses valid quantities",
		func(in string, want float64) {
			got, err := ParseMemoryBytes(in)
			Expect(err).ToNot(HaveOccurred())
			Expect(got).To(Equal(want))
		},
		Entry("100Mi", "100Mi", 104857600.0),
		Entry("1Gi", "1Gi", 1073741824.0),
		Entry("500Ki", "500Ki", 512000.0),
		Entry("0", "0", 0.0),
		Entry("1234", "1234", 1234.0),
		Entry("0Mi", "0Mi", 0.0),
	)

	DescribeTable("rejects invalid quantities",
		func(in string) {
			_, err := ParseMemoryBytes(in)
			Expect(err).To(HaveOccurred())
		},
		Entry("empty", ""),
		Entry("Mi", "Mi"),
		Entry("abc", "abc"),
		Entry("10Zi", "10Zi"),
		Entry("-5Mi", "-5Mi"),
	)
})

var _ = Describe("Sampler", func() {
	It("reduces samples to peak and mean, skipping failed fetches", func() {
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
		Expect(st.Samples).To(Equal(3))
		Expect(st.PeakCores).To(Equal(3.0))
		Expect(st.PeakBytes).To(Equal(60.0))
		Expect(st.MeanCores).To(BeNumerically("~", 2, 1e-9))
		Expect(st.MeanBytes).To(BeNumerically("~", 30, 1e-9))
		Expect(st.Source).To(Equal("fake"))
	})

	It("applies defaults", func() {
		s := NewSampler(0, func() (float64, float64, error) { return 0, 0, errors.New("x") })
		s.Start()
		st := s.Stop()
		Expect(st.Samples).To(BeZero())
		Expect(st.Source).To(Equal("unknown"))
	})
})

var _ = Describe("AutoFetcher", func() {
	It("falls back per sample", func() {
		origP, origA := promQuery, admTopRun
		DeferCleanup(func() { promQuery, admTopRun = origP, origA })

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
		Expect(f.Source()).To(Equal("unknown"))

		// 1. prometheus errors: this sample alone is served by adm top.
		c, m, err := f.Fetch()
		Expect(err).ToNot(HaveOccurred())
		Expect(c).To(BeNumerically("~", 0.25, 1e-9))
		Expect(m).To(Equal(float64(2 * 1024 * 1024)))
		Expect(f.Source()).To(Equal("oc-adm-top"))

		// 2. prometheus recovers: first point is only a baseline -> skipped, no adm top.
		promUp = true
		admBefore := admCalls
		_, _, err = f.Fetch()
		Expect(errors.Is(err, ErrSampleSkipped)).To(BeTrue(), "want ErrSampleSkipped without fallback, got %v", err)
		Expect(admCalls).To(Equal(admBefore))

		// 3. advancing point: served by prometheus.
		promTS, promCPU = 110, 15
		c, m, err = f.Fetch()
		Expect(err).ToNot(HaveOccurred())
		Expect(c).To(BeNumerically("~", 0.5, 1e-9))
		Expect(m).To(Equal(2048.0))
		Expect(f.Source()).To(Equal("prometheus"))
		Expect(admCalls).To(Equal(admBefore))

		// 4. prometheus errors again: prometheus is still tried, adm top serves.
		promUp = false
		promBefore := promCalls
		c, _, err = f.Fetch()
		Expect(err).ToNot(HaveOccurred())
		Expect(c).To(BeNumerically("~", 0.25, 1e-9))
		Expect(f.Source()).To(Equal("oc-adm-top"))
		Expect(promCalls).ToNot(Equal(promBefore))

		// 5. both backends down: error naming both, source unchanged.
		admTopRun = func(string, string) (string, error) { return "", errors.New("adm down") }
		_, _, err = f.Fetch()
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("prom down"))
		Expect(err.Error()).To(ContainSubstring("adm down"))
		Expect(f.Source()).To(Equal("oc-adm-top"), "source after failed sample")
	})
})

var _ = Describe("PrometheusFetcher", func() {
	It("uses sample timestamps, not evaluation times", func() {
		orig := promQuery
		DeferCleanup(func() { promQuery = orig })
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
				Expect(errors.Is(err, ErrSampleSkipped)).To(BeTrue(), "%s: want ErrSampleSkipped, got %v %v %v", st.name, c, m, err)
				continue
			}
			Expect(err).ToNot(HaveOccurred(), st.name)
			Expect(c).To(BeNumerically("~", st.cores, 1e-9), st.name)
			Expect(m).To(Equal(2048.0), st.name)
		}
		Expect(queries[0]).To(ContainSubstring(`container_cpu_usage_seconds_total{namespace="ns",pod="pod",container="c"}[2m]`),
			"cpu query must be a range selector over the collector series")
	})
})

var _ = Describe("WaitForMetrics", func() {
	BeforeEach(func() {
		old := metricsPollInterval
		metricsPollInterval = time.Millisecond
		DeferCleanup(func() { metricsPollInterval = old })
	})

	It("polls through skipped samples until metrics arrive", func() {
		calls := 0
		fetch := func() (float64, float64, error) {
			calls++
			if calls < 3 {
				return 0, 0, ErrSampleSkipped
			}
			return 0.1, 1, nil
		}
		Expect(WaitForMetrics(fetch, time.Second)).To(Succeed())
		Expect(calls).To(Equal(3))
	})

	It("times out carrying the last fetch error", func() {
		err := WaitForMetrics(func() (float64, float64, error) { return 0, 0, errors.New("no series") }, 20*time.Millisecond)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("no series"))
	})
})
