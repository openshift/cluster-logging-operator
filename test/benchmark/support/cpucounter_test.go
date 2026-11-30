package support

import (
	"errors"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("CPUCounter", func() {
	var saved time.Duration

	BeforeEach(func() {
		saved = cpuCounterPollInterval
		cpuCounterPollInterval = time.Millisecond
	})
	AfterEach(func() { cpuCounterPollInterval = saved })

	// readings serves each reading once, then repeats the last one.
	readings := func(rs ...CounterReading) func() (CounterReading, error) {
		i := 0
		return func() (CounterReading, error) {
			r := rs[i]
			if i < len(rs)-1 {
				i++
			}
			return r, nil
		}
	}

	It("returns the counter growth between the start reading and the first scrape at or after end", func() {
		end := time.Unix(1000, 0)
		c := newCPUCounter(readings(
			CounterReading{TS: 900, Seconds: 50},  // start
			CounterReading{TS: 990, Seconds: 200}, // scraped before end: ignored
			CounterReading{TS: 1005, Seconds: 230},
		))
		got, err := c.SecondsUntil(end, time.Second)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeNumerically("~", 180, 1e-9))
	})

	It("retries a failed start reading (loaders are still gated, so waiting is free)", func() {
		n := 0
		c := newCPUCounter(func() (CounterReading, error) {
			n++
			switch n {
			case 1:
				return CounterReading{}, errors.New("thanos timeout")
			case 2:
				return CounterReading{TS: 900, Seconds: 50}, nil
			default:
				return CounterReading{TS: 1001, Seconds: 70}, nil
			}
		})
		got, err := c.SecondsUntil(time.Unix(1000, 0), time.Second)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeNumerically("~", 20, 1e-9))
	})

	It("is unavailable when the start reading keeps failing", func() {
		savedStart := cpuCounterStartTimeout
		cpuCounterStartTimeout = 20 * time.Millisecond
		defer func() { cpuCounterStartTimeout = savedStart }()

		calls := 0
		c := newCPUCounter(func() (CounterReading, error) {
			calls++
			return CounterReading{}, errors.New("thanos unreachable")
		})
		callsAfterStart := calls
		got, err := c.SecondsUntil(time.Unix(1000, 0), time.Second)
		Expect(err).To(MatchError(ContainSubstring("thanos unreachable")))
		Expect(got).To(Equal(CPUSecondsUnavailable))
		Expect(callsAfterStart).To(BeNumerically(">", 1), "start reading must be retried")
		Expect(calls).To(Equal(callsAfterStart), "no end polling after a failed start reading")
	})

	It("is unavailable when no scrape at or after end arrives in time", func() {
		c := newCPUCounter(readings(
			CounterReading{TS: 900, Seconds: 50},
			CounterReading{TS: 950, Seconds: 120},
		))
		got, err := c.SecondsUntil(time.Unix(1000, 0), 20*time.Millisecond)
		Expect(err).To(MatchError(ContainSubstring("no scrape")))
		Expect(got).To(Equal(CPUSecondsUnavailable))
	})

	It("is unavailable when the counter went backwards (container restart)", func() {
		c := newCPUCounter(readings(
			CounterReading{TS: 900, Seconds: 50},
			CounterReading{TS: 1010, Seconds: 3},
		))
		got, err := c.SecondsUntil(time.Unix(1000, 0), time.Second)
		Expect(err).To(MatchError(ContainSubstring("reset")))
		Expect(got).To(Equal(CPUSecondsUnavailable))
	})

	It("tolerates transient read errors while waiting for the end scrape", func() {
		n := 0
		c := newCPUCounter(func() (CounterReading, error) {
			n++
			switch n {
			case 1:
				return CounterReading{TS: 900, Seconds: 50}, nil
			case 2:
				return CounterReading{}, errors.New("transient")
			default:
				return CounterReading{TS: 1001, Seconds: 60}, nil
			}
		})
		got, err := c.SecondsUntil(time.Unix(1000, 0), time.Second)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(BeNumerically("~", 10, 1e-9))
	})
})
