package support

import (
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("ParsePrometheusSamples", func() {
	It("returns every point of the first series", func() {
		resp := map[string]interface{}{"data": map[string]interface{}{"result": []interface{}{
			map[string]interface{}{"values": []interface{}{
				[]interface{}{100.0, "1.5"}, []interface{}{130.0, "4.5"},
			}},
		}}}
		got, err := ParsePrometheusSamples(resp)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal([]CounterReading{{TS: 100, Seconds: 1.5}, {TS: 130, Seconds: 4.5}}))
	})

	It("reports an empty result", func() {
		resp := map[string]interface{}{"data": map[string]interface{}{"result": []interface{}{}}}
		_, err := ParsePrometheusSamples(resp)
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("MeasureCPUSeconds", func() {
	var saved time.Duration
	BeforeEach(func() {
		saved = cpuResolvePollInterval
		cpuResolvePollInterval = time.Millisecond
	})
	AfterEach(func() { cpuResolvePollInterval = saved })

	released := time.Unix(1000, 0)
	drained := time.Unix(1300, 0)

	// series serves samples from a fixed scrape history, filtered to the
	// queried window (at-window, at].
	series := func(samples ...CounterReading) CPUHistory {
		return func(at time.Time, window time.Duration) ([]CounterReading, error) {
			hi := float64(at.UnixNano()) / 1e9
			lo := hi - window.Seconds()
			var out []CounterReading
			for _, s := range samples {
				if s.TS > lo && s.TS <= hi {
					out = append(out, s)
				}
			}
			if len(out) == 0 {
				return nil, errors.New("prometheus returned no series")
			}
			return out, nil
		}
	}

	It("uses the last scrape at or before release and the first at or after the drain", func() {
		h := series(
			CounterReading{TS: 970, Seconds: 9},
			CounterReading{TS: 995, Seconds: 10}, // start: last at or before release
			CounterReading{TS: 1100, Seconds: 80},
			CounterReading{TS: 1290, Seconds: 185},
			CounterReading{TS: 1310, Seconds: 190}, // end: first at or after the drain
			CounterReading{TS: 1340, Seconds: 190.3},
		)
		got, err := MeasureCPUSeconds(h, released, drained, time.Second)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeNumerically("~", 180, 1e-9))
	})

	It("retries until transient query failures clear (history does not expire)", func() {
		good := series(CounterReading{TS: 995, Seconds: 10}, CounterReading{TS: 1310, Seconds: 30})
		failures := 3
		h := func(at time.Time, window time.Duration) ([]CounterReading, error) {
			if failures > 0 {
				failures--
				return nil, errors.New("context deadline exceeded")
			}
			return good(at, window)
		}
		got, err := MeasureCPUSeconds(h, released, drained, time.Second)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeNumerically("~", 20, 1e-9))
	})

	It("waits for a scrape after the drain", func() {
		calls := 0
		h := func(at time.Time, window time.Duration) ([]CounterReading, error) {
			calls++
			samples := []CounterReading{{TS: 995, Seconds: 10}, {TS: 1290, Seconds: 25}}
			if calls > 4 {
				samples = append(samples, CounterReading{TS: 1305, Seconds: 26})
			}
			return series(samples...)(at, window)
		}
		got, err := MeasureCPUSeconds(h, released, drained, time.Second)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeNumerically("~", 16, 1e-9))
	})

	It("is unavailable when nothing was scraped before release", func() {
		h := series(CounterReading{TS: 1010, Seconds: 2}, CounterReading{TS: 1310, Seconds: 30})
		got, err := MeasureCPUSeconds(h, released, drained, time.Second)
		Expect(err).To(MatchError(ContainSubstring("before release")))
		Expect(got).To(Equal(CPUSecondsUnavailable))
	})

	It("is unavailable when the counter reset (container restart)", func() {
		h := series(CounterReading{TS: 995, Seconds: 50}, CounterReading{TS: 1310, Seconds: 3})
		got, err := MeasureCPUSeconds(h, released, drained, time.Second)
		Expect(err).To(MatchError(ContainSubstring("reset")))
		Expect(got).To(Equal(CPUSecondsUnavailable))
	})

	It("gives up after the timeout, naming the last error", func() {
		h := func(time.Time, time.Duration) ([]CounterReading, error) {
			return nil, errors.New("thanos unreachable")
		}
		got, err := MeasureCPUSeconds(h, released, drained, 20*time.Millisecond)
		Expect(err).To(MatchError(ContainSubstring("thanos unreachable")))
		Expect(got).To(Equal(CPUSecondsUnavailable))
	})

	It("is unavailable when the rung has no timestamps", func() {
		got, err := MeasureCPUSeconds(series(), time.Time{}, drained, time.Second)
		Expect(err).To(MatchError(ContainSubstring("timestamps")))
		Expect(got).To(Equal(CPUSecondsUnavailable))
	})
})

var _ = Describe("ResolveMissingCPU", func() {
	var saved time.Duration
	BeforeEach(func() {
		saved = cpuResolvePollInterval
		cpuResolvePollInterval = time.Millisecond
	})
	AfterEach(func() { cpuResolvePollInterval = saved })

	It("fills in only the rungs whose cpu is missing, and their gigacycles", func() {
		rungs := []RungResult{
			{Namespace: "ns-a", Pod: "functional", ReleasedAt: time.Unix(1000, 0), DrainedAt: time.Unix(1300, 0),
				CPUSeconds: CPUSecondsUnavailable, CPUMHz: 3000, CPUGigacycles: CPUSecondsUnavailable},
			{Namespace: "ns-b", Pod: "functional", CPUSeconds: 50, CPUMHz: 3000, CPUGigacycles: 150},
		}
		var asked []string
		errs := ResolveMissingCPU(rungs, time.Second, func(ns, pod string) CPUHistory {
			asked = append(asked, ns)
			return func(at time.Time, _ time.Duration) ([]CounterReading, error) {
				if at.Before(time.Unix(1300, 0)) {
					return []CounterReading{{TS: 990, Seconds: 1}}, nil
				}
				return []CounterReading{{TS: 1305, Seconds: 61}}, nil
			}
		})
		Expect(errs).To(BeEmpty())
		Expect(asked).To(Equal([]string{"ns-a"}))
		Expect(rungs[0].CPUSeconds).To(BeNumerically("~", 60, 1e-9))
		Expect(rungs[0].CPUGigacycles).To(BeNumerically("~", 180, 1e-9))
		Expect(rungs[1].CPUSeconds).To(Equal(50.0))
	})

	It("reports the rungs it could not resolve", func() {
		rungs := []RungResult{{Namespace: "ns-a", Loaders: 10, Rate: 12000, ReleasedAt: time.Unix(1000, 0), DrainedAt: time.Unix(1300, 0),
			CPUSeconds: CPUSecondsUnavailable, CPUGigacycles: CPUSecondsUnavailable}}
		errs := ResolveMissingCPU(rungs, 10*time.Millisecond, func(string, string) CPUHistory {
			return func(time.Time, time.Duration) ([]CounterReading, error) { return nil, errors.New("down") }
		})
		Expect(errs).To(HaveLen(1))
		Expect(errs[0]).To(MatchError(And(ContainSubstring("10 loaders"), ContainSubstring("down"))))
		Expect(rungs[0].CPUSeconds).To(Equal(CPUSecondsUnavailable))
	})
})

var _ = Describe("ParseCPUMHz", func() {
	It("averages the cpu MHz lines of /proc/cpuinfo", func() {
		cpuinfo := "processor\t: 0\ncpu MHz\t\t: 3600.000\nprocessor\t: 1\ncpu MHz\t\t: 3700.000\nflags\t\t: fpu\n"
		got, err := ParseCPUMHz(cpuinfo)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeNumerically("~", 3650, 1e-9))
	})

	It("reports input without cpu MHz lines", func() {
		_, err := ParseCPUMHz("processor\t: 0\n")
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("SampleCPUMHz", func() {
	It("samples across the window and returns the mean of the readings that parsed", func() {
		readings := []string{"cpu MHz : 3000\n", "garbage", "cpu MHz : 3400\n"}
		i := 0
		got := SampleCPUMHz(func() (string, error) {
			r := readings[min(i, len(readings)-1)]
			i++
			return r, nil
		}, 50*time.Millisecond, 20*time.Millisecond)
		Expect(i).To(BeNumerically(">=", 3))
		Expect(got).To(BeNumerically(">=", 3000))
		Expect(got).To(BeNumerically("<=", 3400))
	})

	It("waits out the whole window", func() {
		start := time.Now()
		SampleCPUMHz(func() (string, error) { return "cpu MHz : 3000\n", nil }, 60*time.Millisecond, 25*time.Millisecond)
		Expect(time.Since(start)).To(BeNumerically(">=", 60*time.Millisecond))
	})

	It("is unavailable when no reading parses", func() {
		got := SampleCPUMHz(func() (string, error) { return "", errors.New("exec failed") }, 30*time.Millisecond, 10*time.Millisecond)
		Expect(got).To(Equal(CPUMHzUnavailable))
	})
})

var _ = Describe("Gigacycles", func() {
	DescribeTable("multiplies cpu seconds by GHz, unavailable when either input is",
		func(sec, mhz, want float64) { Expect(Gigacycles(sec, mhz)).To(BeNumerically("~", want, 1e-9)) },
		Entry("both known", 180.0, 3200.0, 576.0),
		Entry("cpu unavailable", CPUSecondsUnavailable, 3200.0, CPUSecondsUnavailable),
		Entry("clock unavailable", 180.0, CPUMHzUnavailable, CPUSecondsUnavailable),
	)
})
