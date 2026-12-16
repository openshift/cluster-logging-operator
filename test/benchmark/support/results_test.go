package support

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// tempDir creates a temp dir removed when the spec ends.
func tempDir() string {
	dir, err := os.MkdirTemp("", "benchmark-support-")
	Expect(err).ToNot(HaveOccurred())
	DeferCleanup(os.RemoveAll, dir)
	return dir
}

var _ = Describe("ComputeLossRatio", func() {
	DescribeTable("computes the ratio",
		func(sent, received int, want float64) {
			Expect(ComputeLossRatio(sent, received)).To(Equal(want))
		},
		Entry("nothing sent", 0, 0, 0.0),
		Entry("one percent lost", 100, 99, 0.01),
		Entry("nothing lost", 100, 100, 0.0),
	)
})

var _ = Describe("ComputeCeiling", func() {
	It("returns the highest rate below the loss threshold before the first failure", func() {
		rungs := []RungResult{
			{Rate: 1000, LossRatio: 0},
			{Rate: 2000, LossRatio: 0},
			{Rate: 4000, LossRatio: 0.02},
			{Rate: 8000, LossRatio: 0.5},
		}
		Expect(ComputeCeiling(rungs, 0.01)).To(Equal(2000))
	})

	It("ignores a lossless rung above the first failure, such as a speculative parallel rung", func() {
		rungs := []RungResult{
			{Rate: 16000, LossRatio: 0},
			{Rate: 12000, LossRatio: 0},
			{Rate: 14000, LossRatio: 0.02},
			{Rate: 1000, LossRatio: 0},
		}
		Expect(ComputeCeiling(rungs, 0.01)).To(Equal(12000))
	})

	It("returns 0 when all rungs fail", func() {
		failing := []RungResult{
			{Rate: 1000, LossRatio: 0.1},
			{Rate: 2000, LossRatio: 0.2},
		}
		Expect(ComputeCeiling(failing, 0.01)).To(BeZero())
	})

	It("returns 0 when there are no rungs", func() {
		Expect(ComputeCeiling(nil, 0.01)).To(BeZero())
	})
})

var _ = Describe("SuiteResult", func() {
	It("round-trips through Write and LoadSuiteResult", func() {
		dir := tempDir()
		want := SuiteResult{
			Suite:          "singlecontainer",
			Timestamp:      time.Date(2026, 11, 27, 10, 30, 0, 0, time.UTC),
			Seed:           42,
			ClusterVersion: "4.20.0",
			Rungs: []RungResult{
				{
					Loaders:       2,
					Rate:          1000,
					Sent:          120000,
					SentEstimated: true,
					Received:      120000,
					Throughput:    1000,
					LossRatio:     0,
					Resources: ResourceStats{
						Samples:   24,
						MeanCores: 0.25,
						PeakCores: 0.4,
						MeanBytes: 1.5e8,
						PeakBytes: 2e8,
						Source:    "metrics-server",
					},
				},
			},
			Ceiling: 1000,
		}

		path, err := want.Write(dir)
		Expect(err).ToNot(HaveOccurred())
		Expect(path).To(Equal(filepath.Join(dir, "benchmark", "singlecontainer-results.json")))
		_, err = os.Stat(path)
		Expect(err).ToNot(HaveOccurred(), "expected artifact at %q", path)

		got, err := LoadSuiteResult(path)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(want), "round trip mismatch")
	})
})

var _ = Describe("ResolveCeiling", func() {
	var written string

	BeforeEach(func() {
		artifact := SuiteResult{Suite: "singlecontainer", Ceiling: 4000}
		var err error
		written, err = artifact.Write(tempDir())
		Expect(err).ToNot(HaveOccurred())
	})

	It("prefers the env value over the artifact", func() {
		got, err := ResolveCeiling(2000, written)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(2000))
	})

	It("uses the artifact when env is unset", func() {
		got, err := ResolveCeiling(0, written)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(4000))
	})

	It("errors when the artifact is missing and env is unset", func() {
		missingPath := filepath.Join(tempDir(), "benchmark", "singlecontainer-results.json")
		_, err := ResolveCeiling(0, missingPath)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("BENCHMARK_CEILING"))
		Expect(err.Error()).To(ContainSubstring("singlecontainer"), "error should mention running singlecontainer first")
	})

	It("errors when the artifact has a zero ceiling and env is unset", func() {
		zeroPath, err := SuiteResult{Suite: "singlecontainer", Ceiling: 0}.Write(tempDir())
		Expect(err).ToNot(HaveOccurred())
		_, err = ResolveCeiling(0, zeroPath)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("BENCHMARK_CEILING"))
	})
})

var _ = Describe("SuiteResult.Summary", func() {
	It("renders a header, one row per rung, the ceiling marker and the estimated marker", func() {
		r := SuiteResult{
			Suite: "singlecontainer",
			Rungs: []RungResult{
				{Loaders: 2, Rate: 1000, Sent: 1000, Received: 1000, Throughput: 1000, LossRatio: 0,
					Resources: ResourceStats{MeanCores: 0.1, PeakCores: 0.2, MeanBytes: 1 << 20, PeakBytes: 2 << 20}},
				{Loaders: 2, Rate: 2000, Sent: 2000, Received: 1990, Throughput: 1990, LossRatio: 0.005,
					Resources: ResourceStats{MeanCores: 0.3, PeakCores: 0.5, MeanBytes: 3 << 20, PeakBytes: 4 << 20}},
				{Loaders: 2, Rate: 4000, Sent: 4000, Received: 3000, Throughput: 3000, LossRatio: 0.25,
					Resources: ResourceStats{MeanCores: 0.9, PeakCores: 1.2, MeanBytes: 5 << 20, PeakBytes: 6 << 20}},
			},
			Ceiling: 2000,
		}

		out := r.Summary()
		for _, header := range []string{"Loaders", "Rate", "Sent", "Received", "Throughput", "Loss", "CPU", "Mem"} {
			Expect(out).To(ContainSubstring(header), "Summary() missing header %q", header)
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		// header + one line per rung
		Expect(lines).To(HaveLen(1+len(r.Rungs)), out)
		for i, rung := range r.Rungs {
			fields := strings.Fields(lines[1+i])
			Expect(len(fields)).To(BeNumerically(">=", 2), "row %d: %q", i, lines[1+i])
			Expect(fields[1]).To(Equal(strconv.Itoa(rung.Rate)), "row %d does not carry rate %d: %q", i, rung.Rate, lines[1+i])
		}
		ceilingLines := 0
		for _, line := range lines[1:] {
			if strings.Contains(line, "<- ceiling") {
				ceilingLines++
				Expect(line).To(ContainSubstring("2000"), "ceiling marker on wrong row")
			}
		}
		Expect(ceilingLines).To(Equal(1), "expected exactly one ceiling row:\n%s", out)

		Expect(out).ToNot(ContainSubstring("sent estimated"), "no rung is estimated but summary marks one")
		r.Rungs[2].SentEstimated = true
		lines = strings.Split(strings.TrimSpace(r.Summary()), "\n")
		Expect(lines[3]).To(ContainSubstring("(sent estimated)"))
		Expect(lines[1]).ToNot(ContainSubstring("(sent estimated)"))
	})
})

var _ = Describe("FormatRung", func() {
	It("renders the rung fields and flags estimated sent counts", func() {
		r := RungResult{Loaders: 1, Rate: 1000, Sent: 59000, Received: 59000,
			Resources: ResourceStats{Samples: 12, MeanCores: 0.25, PeakCores: 0.5, MeanBytes: 100 << 20, PeakBytes: 120 << 20, Source: "prometheus"}}
		got := FormatRung(r)
		for _, want := range []string{"rate=1000", "sent=59000 received=59000", "cpu(mean/peak)=0.250/0.500", "mem(mean/peak MiB)=100.0/120.0", "samples=12", "source=prometheus"} {
			Expect(got).To(ContainSubstring(want))
		}
		r.SentEstimated = true
		Expect(FormatRung(r)).To(ContainSubstring("sent=59000 (ESTIMATED)"))
	})
})

var _ = Describe("ComputeNodeCeilings", func() {
	It("computes each node's ceiling from its own rungs, and the lowest across nodes", func() {
		rungs := []RungResult{
			{Node: "fast", Rate: 12000, LossRatio: 0},
			{Node: "fast", Rate: 14000, LossRatio: 0.005},
			{Node: "fast", Rate: 16000, LossRatio: 0.03},
			{Node: "slow", Rate: 12000, LossRatio: 0},
			{Node: "slow", Rate: 14000, LossRatio: 0.029},
		}
		got := ComputeNodeCeilings(rungs, 0.01)
		Expect(got).To(Equal(map[string]int{"fast": 14000, "slow": 12000}))
		Expect(LowestCeiling(got)).To(Equal(12000))
	})

	It("returns no ceilings and a zero lowest ceiling for no rungs", func() {
		got := ComputeNodeCeilings(nil, 0.01)
		Expect(got).To(BeEmpty())
		Expect(LowestCeiling(got)).To(BeZero())
	})
})

var _ = Describe("LadderRate", func() {
	rates := []int{1000, 2000, 4000}

	DescribeTable("walks the configured rates, then steps past them up to the cap",
		func(i, wantRate int, wantOK bool) {
			rate, ok := LadderRate(i, rates, 2000, 9000)
			Expect(ok).To(Equal(wantOK))
			if wantOK {
				Expect(rate).To(Equal(wantRate))
			}
		},
		Entry("first configured rate", 0, 1000, true),
		Entry("last configured rate", 2, 4000, true),
		Entry("first step past the list", 3, 6000, true),
		Entry("second step", 4, 8000, true),
		Entry("past the cap", 5, 0, false),
	)

	It("stops at the end of the list when the step is zero", func() {
		_, ok := LadderRate(3, rates, 0, 40000)
		Expect(ok).To(BeFalse())
	})
})

var _ = Describe("ComputeNodeCeilingBounded", func() {
	It("records whether each node observed a rung over the loss threshold", func() {
		rungs := []RungResult{
			{Node: "a", Rate: 16000, LossRatio: 0},
			{Node: "a", Rate: 18000, LossRatio: 0.02},
			{Node: "b", Rate: 40000, LossRatio: 0},
		}
		Expect(ComputeNodeCeilingBounded(rungs, 0.01)).To(Equal(map[string]bool{"a": true, "b": false}))
	})
})

var _ = Describe("SweepRate", func() {
	DescribeTable("backs off from the ceiling by the safety factor, rounded down to 100 lps",
		func(ceiling int, safety float64, want int) {
			Expect(SweepRate(ceiling, safety)).To(Equal(want))
		},
		Entry("20% below 18,000", 18000, 0.2, 14400),
		Entry("rounds down to a whole 100", 17000, 0.2, 13600),
		Entry("rounds down, not to nearest", 12345, 0.2, 9800),
		Entry("no safety factor", 16000, 0.0, 16000),
		Entry("never below 100 lps", 100, 0.5, 100),
	)
})

var _ = Describe("BaselineSweepRate", func() {
	It("uses the recorded sweep rate", func() {
		Expect(BaselineSweepRate(Baseline{Ceiling: 18000, SweepRate: 14400})).To(Equal(14400))
	})
	It("falls back to the ceiling for a baseline recorded before the safety factor", func() {
		Expect(BaselineSweepRate(Baseline{Ceiling: 16000})).To(Equal(16000))
	})
})
