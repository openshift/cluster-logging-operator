package support

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("median", func() {
	DescribeTable("returns the middle value without reordering the input",
		func(in []float64, want float64) {
			orig := append([]float64(nil), in...)
			Expect(median(in)).To(Equal(want))
			Expect(in).To(Equal(orig), "median must not modify its input")
		},
		Entry("empty", []float64(nil), 0.0),
		Entry("single", []float64{4}, 4.0),
		Entry("odd, unsorted", []float64{9, 1, 5}, 5.0),
		Entry("even averages the middle pair", []float64{4, 1, 3, 2}, 2.5),
	)
})

var _ = Describe("FitTheilSen", func() {
	It("recovers an exact line", func() {
		f, err := FitTheilSen([]float64{1, 2, 3, 4}, []float64{3, 5, 7, 9})
		Expect(err).ToNot(HaveOccurred())
		Expect(f.Slope).To(Equal(2.0))
		Expect(f.Intercept).To(Equal(1.0))
		Expect(f.ResidualStd).To(BeZero())
		Expect(f.N).To(Equal(4))
		Expect(f.Points).To(Equal([]Point{{1, 3}, {2, 5}, {3, 7}, {4, 9}}))
	})

	It("takes the median pairwise slope and median offset, ignoring an outlier", func() {
		// Pairwise slopes: (0,1)=1 (0,2)=1 (0,3)=1 (0,4)=6 (1,2)=1 (1,3)=1
		// (1,4)=7.667 (2,3)=1 (2,4)=11 (3,4)=21 -> median of 10 = (1+1)/2 = 1.
		// Offsets y-x: 0,0,0,0,20 -> median 0. Residuals 0,0,0,0,20.
		f, err := FitTheilSen([]float64{0, 1, 2, 3, 4}, []float64{0, 1, 2, 3, 24})
		Expect(err).ToNot(HaveOccurred())
		Expect(f.Slope).To(Equal(1.0))
		Expect(f.Intercept).To(Equal(0.0))
		Expect(f.ResidualStd).To(BeNumerically("~", math.Sqrt(400.0/5), 1e-12))
	})

	It("averages the middle slopes for an even slope count", func() {
		// Slopes: (0,1)=2 (0,2)=1.5 (0,3)=2 (1,2)=1 (1,3)=2 (2,3)=3
		// sorted 1,1.5,2,2,2,3 -> median 2. Offsets y-2x: 0,0,-1,0 -> median 0.
		f, err := FitTheilSen([]float64{0, 1, 2, 3}, []float64{0, 2, 3, 6})
		Expect(err).ToNot(HaveOccurred())
		Expect(f.Slope).To(Equal(2.0))
		Expect(f.Intercept).To(Equal(0.0))
		Expect(f.ResidualStd).To(BeNumerically("~", math.Sqrt(1.0/4), 1e-12))
	})

	It("skips pairs with equal x", func() {
		// (1,2) and (1,4) share x; remaining slopes from x=1 to x=3 (y=6):
		// (2->6)/2=2, (4->6)/2=1 -> median 1.5.
		f, err := FitTheilSen([]float64{1, 1, 3}, []float64{2, 4, 6})
		Expect(err).ToNot(HaveOccurred())
		Expect(f.Slope).To(Equal(1.5))
		// Offsets: 0.5, 2.5, 1.5 -> median 1.5.
		Expect(f.Intercept).To(Equal(1.5))
	})

	It("rejects fewer than two points", func() {
		f, err := FitTheilSen([]float64{1}, []float64{2})
		Expect(err).To(MatchError(ErrTooFewPoints))
		Expect(f).To(Equal(Fit{N: 1}))

		f, err = FitTheilSen(nil, nil)
		Expect(err).To(MatchError(ErrTooFewPoints))
		Expect(f).To(Equal(Fit{}))
	})

	It("rejects constant x", func() {
		f, err := FitTheilSen([]float64{5, 5, 5}, []float64{1, 2, 3})
		Expect(err).To(MatchError(ErrConstantX))
		Expect(f).To(Equal(Fit{N: 3}))
	})

	It("rejects mismatched lengths", func() {
		_, err := FitTheilSen([]float64{1, 2}, []float64{1})
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("MedianFixedRung", func() {
	It("takes medians, skips unreached drains and unmeasured cpu, and keeps the worst loss", func() {
		reps := []RungResult{
			{Resources: ResourceStats{MeanCores: 0.3, MeanBytes: 300}, CPUSeconds: 30, CPUMHz: 3000, CPUGigacycles: 90, TimeToConsumeMs: 1000, LossRatio: 0},
			{Resources: ResourceStats{MeanCores: 0.1, MeanBytes: 100}, CPUSeconds: CPUSecondsUnavailable, CPUMHz: CPUMHzUnavailable, CPUGigacycles: CPUSecondsUnavailable, TimeToConsumeMs: TimeToConsumeUnreached, LossRatio: 0.02},
			{Resources: ResourceStats{MeanCores: 0.2, MeanBytes: 200}, CPUSeconds: 20, CPUMHz: 3500, CPUGigacycles: 70, TimeToConsumeMs: 3000, LossRatio: 0},
		}
		f := MedianFixedRung(1000, reps)
		Expect(f.Rate).To(Equal(1000))
		Expect(f.Reps).To(Equal(3))
		Expect(f.MeanCores).To(Equal(0.2))
		Expect(f.MeanBytes).To(Equal(200.0))
		Expect(f.CPUSeconds).To(Equal(25.0))
		Expect(f.CPUMHz).To(Equal(3250.0))
		Expect(f.CPUGigacycles).To(Equal(80.0))
		Expect(f.TimeToConsumeMs).To(BeEquivalentTo(2000))
		Expect(f.LossRatio).To(Equal(0.02))
		Expect(f.Repetitions).To(HaveLen(3))
	})

	It("reports unreached when no repetition drained", func() {
		f := MedianFixedRung(1000, []RungResult{{TimeToConsumeMs: TimeToConsumeUnreached, CPUSeconds: CPUSecondsUnavailable, CPUMHz: CPUMHzUnavailable, CPUGigacycles: CPUSecondsUnavailable}})
		Expect(f.TimeToConsumeMs).To(Equal(TimeToConsumeUnreached))
		Expect(f.CPUSeconds).To(Equal(CPUSecondsUnavailable))
		Expect(f.CPUMHz).To(Equal(CPUMHzUnavailable))
		Expect(f.CPUGigacycles).To(Equal(CPUSecondsUnavailable))
	})
})

var _ = Describe("CurvePoints and FitCurves", func() {
	rungs := []RungResult{
		{Loaders: 10, Resources: ResourceStats{MeanBytes: 100}, CPUGigacycles: 100, TimeToConsumeMs: 1000},
		{Loaders: 20, Resources: ResourceStats{MeanBytes: 200}, CPUGigacycles: CPUSecondsUnavailable, TimeToConsumeMs: TimeToConsumeUnreached},
		{Loaders: 30, Resources: ResourceStats{MeanBytes: 300}, CPUGigacycles: 300, TimeToConsumeMs: 3000},
	}

	It("extracts per-metric points, skipping unreached drains and unmeasured cpu", func() {
		xs, ys := CurvePoints(rungs, CurveCPUGigacycles)
		Expect(xs).To(Equal([]float64{10, 30}))
		Expect(ys).To(Equal([]float64{100, 300}))
		xs, ys = CurvePoints(rungs, CurveMemMean)
		Expect(xs).To(Equal([]float64{10, 20, 30}))
		Expect(ys).To(Equal([]float64{100, 200, 300}))
		xs, ys = CurvePoints(rungs, CurveTimeToConsume)
		Expect(xs).To(Equal([]float64{10, 30}))
		Expect(ys).To(Equal([]float64{1000, 3000}))
		xs, _ = CurvePoints(rungs, "bogus")
		Expect(xs).To(BeEmpty())
	})

	It("fits every metric and reports unfittable ones", func() {
		fits, errs := FitCurves(rungs)
		Expect(errs).To(BeEmpty())
		Expect(fits).To(HaveKey(CurveCPUGigacycles))
		Expect(fits[CurveCPUGigacycles].Slope).To(BeNumerically("~", 10, 1e-12))
		Expect(fits[CurveMemMean].Slope).To(BeNumerically("~", 10, 1e-12))
		Expect(fits[CurveTimeToConsume].Slope).To(BeNumerically("~", 100, 1e-12))

		fits, errs = FitCurves(rungs[:1])
		Expect(fits).To(BeEmpty())
		Expect(errs).To(HaveLen(3))
	})
})

var _ = Describe("Baseline", func() {
	It("round-trips through JSON", func() {
		b := Baseline{
			GeneratedAt:      time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC),
			Node:             "node-a",
			ClusterVersion:   "4.22.0",
			ProducedByCommit: "abc123",
			Seed:             1,
			RunDuration:      "2m0s",
			Ceiling:          8000,
			LoaderCounts:     []int{10, 20},
			SweepOrderSeed:   42,
			SweepOrder:       []int{20, 10},
			FixedRung: FixedRung{Rate: 1000, Reps: 3, MeanCores: 0.2, MeanBytes: 1 << 26, CPUGigacycles: 9.5, TimeToConsumeMs: 121000,
				Repetitions: []RungResult{{Loaders: 1, Rate: 1000, TimeToConsumeMs: 121000, Node: "node-a"}}},
			Curves: map[string]Fit{
				CurveCPUGigacycles: {Slope: 0.01, Intercept: 180, ResidualStd: 0.5, N: 2, Points: []Point{{10, 180.1}, {20, 180.2}}},
			},
			Horizontal: []RungResult{{Loaders: 10, Rate: 8000}, {Loaders: 20, Rate: 8000}},
		}
		path := filepath.Join(GinkgoT().TempDir(), "nested", "viaq-v1.json")
		Expect(b.Write(path)).To(Succeed())

		got, err := LoadBaseline(path)
		Expect(err).ToNot(HaveOccurred())
		Expect(got).To(Equal(b))

		data, err := os.ReadFile(path)
		Expect(err).ToNot(HaveOccurred())
		for _, key := range []string{`"fixedRung"`, `"curves"`, `"cpuGigacycles"`, `"cpuSeconds"`, `"cpuMHz"`, `"sweepOrderSeed"`, `"sweepOrder"`, `"residualStd"`, `"producedByCommit"`, `"timeToConsumeMs"`, `"node"`, `"clusterVersion"`} {
			Expect(string(data)).To(ContainSubstring(key))
		}
	})

	It("reports a missing or malformed file", func() {
		_, err := LoadBaseline(filepath.Join(GinkgoT().TempDir(), "absent.json"))
		Expect(err).To(HaveOccurred())

		path := filepath.Join(GinkgoT().TempDir(), "bad.json")
		Expect(os.WriteFile(path, []byte("{"), 0o644)).To(Succeed())
		_, err = LoadBaseline(path)
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("CompareFixed", func() {
	base := FixedRung{Rate: 1000, CPUGigacycles: 1.0, MeanBytes: 1000}

	DescribeTable("gates total cpu and memory at baseline x (1 + tol)",
		func(cpuSec, bytes float64, wantFailures int, wantSubstr string) {
			got := CompareFixed(base, FixedRung{Rate: 1000, CPUGigacycles: cpuSec, MeanBytes: bytes}, 0.15)
			Expect(got).To(HaveLen(wantFailures), "failures: %v", got)
			if wantSubstr != "" {
				Expect(strings.Join(got, "\n")).To(ContainSubstring(wantSubstr))
			}
		},
		Entry("equal passes", 1.0, 1000.0, 0, ""),
		Entry("at the limit passes", 1.15, 1149.0, 0, ""),
		Entry("improvement passes", 0.5, 500.0, 0, ""),
		Entry("cpu over fails", 1.16, 1000.0, 1, "cpuGigacycles"),
		Entry("memory over fails", 1.0, 1151.0, 1, "meanBytes"),
		Entry("both over fail", 2.0, 2000.0, 2, ""),
	)

	It("fails on any loss", func() {
		got := CompareFixed(base, FixedRung{Rate: 1000, CPUGigacycles: 1, MeanBytes: 1000, LossRatio: 0.0001}, 0.15)
		Expect(got).To(HaveLen(1))
		Expect(got[0]).To(ContainSubstring("zero loss"))
	})

	It("fails when total cpu was not measured in any repetition", func() {
		got := CompareFixed(base, FixedRung{Rate: 1000, CPUGigacycles: CPUSecondsUnavailable, MeanBytes: 1000}, 0.15)
		Expect(got).To(HaveLen(1))
		Expect(got[0]).To(ContainSubstring("not measured"))
	})

	It("fails on a non-positive baseline value", func() {
		got := CompareFixed(FixedRung{CPUGigacycles: 0, MeanBytes: 1000}, FixedRung{CPUGigacycles: 0, MeanBytes: 1000}, 0.15)
		Expect(got).To(HaveLen(1))
		Expect(got[0]).To(ContainSubstring("regenerate"))
	})
})

var _ = Describe("CompareCurve", func() {
	base := Fit{Slope: 2, Intercept: 100, ResidualStd: 1, N: 8}

	DescribeTable("slope and residual-variance boundaries",
		func(cur Fit, wantFailures, wantWarnings int) {
			// A metric with no resolution floor, so only the relative
			// tolerances decide.
			f, w := CompareCurve("unfloored", base, cur, 0.25, 3)
			Expect(f).To(HaveLen(wantFailures), "failures: %v", f)
			Expect(w).To(HaveLen(wantWarnings), "warnings: %v", w)
		},
		Entry("identical passes", Fit{Slope: 2, Intercept: 100, ResidualStd: 1, N: 8}, 0, 0),
		Entry("slope at limit passes", Fit{Slope: 2.5, Intercept: 100, ResidualStd: 1, N: 8}, 0, 0),
		Entry("slope over limit fails", Fit{Slope: 2.51, Intercept: 100, ResidualStd: 1, N: 8}, 1, 0),
		Entry("lower slope passes", Fit{Slope: 0, Intercept: 100, ResidualStd: 1, N: 8}, 0, 0),
		Entry("variance at limit passes", Fit{Slope: 2, Intercept: 100, ResidualStd: math.Sqrt(3), N: 8}, 0, 0),
		Entry("variance over limit fails", Fit{Slope: 2, Intercept: 100, ResidualStd: 1.75, N: 8}, 1, 0),
		Entry("intercept shift warns only", Fit{Slope: 2, Intercept: 200, ResidualStd: 1, N: 8}, 0, 1),
		Entry("intercept within tolerance is silent", Fit{Slope: 2, Intercept: 125, ResidualStd: 1, N: 8}, 0, 0),
		Entry("negative intercept shift warns", Fit{Slope: 2, Intercept: 10, ResidualStd: 1, N: 8}, 0, 1),
		Entry("point-count mismatch warns", Fit{Slope: 2, Intercept: 100, ResidualStd: 1, N: 7}, 0, 1),
		Entry("slope and variance both fail", Fit{Slope: 5, Intercept: 100, ResidualStd: 5, N: 8}, 2, 0),
	)

	It("applies the slope tolerance to the magnitude of a negative baseline slope", func() {
		neg := Fit{Slope: -4, Intercept: 100, ResidualStd: 1, N: 8}
		// limit = -4 + 4*0.25 = -3
		f, _ := CompareCurve("memMean", neg, Fit{Slope: -3, Intercept: 100, ResidualStd: 1, N: 8}, 0.25, 3)
		Expect(f).To(BeEmpty())
		f, _ = CompareCurve("memMean", neg, Fit{Slope: -2.9, Intercept: 100, ResidualStd: 1, N: 8}, 0.25, 3)
		Expect(f).To(HaveLen(1))
	})

	It("names the metric and both values in messages", func() {
		f, w := CompareCurve("timeToConsumeMs", base, Fit{Slope: 3, Intercept: 300, ResidualStd: 1, N: 8}, 0.25, 3)
		Expect(f).To(HaveLen(1))
		Expect(f[0]).To(ContainSubstring("timeToConsumeMs slope"))
		Expect(f[0]).To(ContainSubstring("3 per loader"))
		Expect(f[0]).To(ContainSubstring("baseline 2"))
		Expect(w).To(HaveLen(1))
		Expect(w[0]).To(ContainSubstring("intercept"))
	})
})

var _ = Describe("CompareCurve noise floors", func() {
	// Baseline sweep x span: 10..80 loaders = 70.
	sweep := func(ys ...float64) []Point {
		pts := make([]Point, len(ys))
		for i, y := range ys {
			pts[i] = Point{X: float64(10 * (i + 1)), Y: y}
		}
		return pts
	}
	flat := sweep(120000, 120000, 120000, 120000, 120000, 120000, 120000, 120000)

	// timeToConsumeMs resolution is 1000 ms: slope floor = 1000/70 ms per
	// loader, variance floor = 1000^2.
	ttcSlopeFloor := 1000.0 / 70

	DescribeTable("a zero-slope, zero-spread timeToConsumeMs baseline",
		func(cur Fit, wantFailures int, wantSubstr string) {
			base := Fit{Slope: 0, Intercept: 120000, ResidualStd: 0, N: 8, Points: flat}
			f, _ := CompareCurve(CurveTimeToConsume, base, cur, 0.25, 3)
			Expect(f).To(HaveLen(wantFailures), "failures: %v", f)
			if wantSubstr != "" {
				Expect(f[0]).To(ContainSubstring(wantSubstr))
			}
		},
		Entry("small positive slope passes", Fit{Slope: 10, Intercept: 120000, N: 8}, 0, ""),
		Entry("slope at the floor passes", Fit{Slope: ttcSlopeFloor, Intercept: 120000, N: 8}, 0, ""),
		Entry("slope just over the floor fails", Fit{Slope: ttcSlopeFloor * 1.01, Intercept: 120000, N: 8}, 1, "slope"),
		Entry("small residual spread passes", Fit{Intercept: 120000, ResidualStd: 900, N: 8}, 0, ""),
		Entry("spread at the floor passes", Fit{Intercept: 120000, ResidualStd: 1000, N: 8}, 0, ""),
		Entry("spread just over the floor fails", Fit{Intercept: 120000, ResidualStd: 1001, N: 8}, 1, "residual variance"),
	)

	It("lets a flat slope pass a slightly negative baseline slope", func() {
		base := Fit{Slope: -0.001, Intercept: 120000, N: 8, Points: flat}
		f, _ := CompareCurve(CurveTimeToConsume, base, Fit{Slope: 0, Intercept: 120000, N: 8}, 0.25, 3)
		Expect(f).To(BeEmpty())
	})

	It("uses the baseline residual spread when it exceeds the resolution", func() {
		// cpuGigacycles resolution 3.5; residualStd 7 dominates:
		// floor = 7/70 = 0.1 gigacycles per loader over a zero baseline slope.
		base := Fit{Slope: 0, Intercept: 180, ResidualStd: 7, N: 8, Points: flat}
		f, _ := CompareCurve(CurveCPUGigacycles, base, Fit{Slope: 0.1, Intercept: 180, ResidualStd: 7, N: 8}, 0.25, 3)
		Expect(f).To(BeEmpty())
		f, _ = CompareCurve(CurveCPUGigacycles, base, Fit{Slope: 0.101, Intercept: 180, ResidualStd: 7, N: 8}, 0.25, 3)
		Expect(f).To(HaveLen(1))
	})

	It("applies the cpuGigacycles resolution floors to a noise-free baseline", func() {
		base := Fit{Slope: 0, Intercept: 580, ResidualStd: 0, N: 8, Points: flat}
		// slope floor 3.5/70 = 0.05 gigacycles per loader, variance floor 3.5^2
		f, _ := CompareCurve(CurveCPUGigacycles, base, Fit{Slope: 0.049, Intercept: 580, ResidualStd: 3.5, N: 8}, 0.25, 3)
		Expect(f).To(BeEmpty())
		f, _ = CompareCurve(CurveCPUGigacycles, base, Fit{Slope: 0.051, Intercept: 580, ResidualStd: 3.51, N: 8}, 0.25, 3)
		Expect(f).To(HaveLen(2))
	})

	It("keeps the relative tolerance when it is looser than the floor", func() {
		// memMean slope 1 MiB/loader, residualStd 0: floor 1 MiB/70 is far
		// below the 25% relative allowance.
		base := Fit{Slope: 1 << 20, Intercept: 1 << 28, N: 8, Points: flat}
		f, _ := CompareCurve(CurveMemMean, base, Fit{Slope: 1.25 * (1 << 20), Intercept: 1 << 28, N: 8}, 0.25, 3)
		Expect(f).To(BeEmpty())
		f, _ = CompareCurve(CurveMemMean, base, Fit{Slope: 1.26 * (1 << 20), Intercept: 1 << 28, N: 8}, 0.25, 3)
		Expect(f).To(HaveLen(1))
	})
})

var _ = Describe("CompareBaselines", func() {
	curves := map[string]Fit{
		CurveCPUGigacycles: {Slope: 1, Intercept: 10, ResidualStd: 1, N: 3},
		CurveMemMean:       {Slope: 1, Intercept: 10, ResidualStd: 1, N: 3},
		CurveTimeToConsume: {Slope: 1, Intercept: 10, ResidualStd: 1, N: 3},
	}
	base := Baseline{FixedRung: FixedRung{Rate: 1000, CPUGigacycles: 1, MeanBytes: 1}, Curves: curves}

	It("passes an identical run", func() {
		got := base
		got.Horizontal = []RungResult{{Loaders: 10}}
		f, w := CompareBaselines(base, got, 0.15, 0.25, 3)
		Expect(f).To(BeEmpty())
		Expect(w).To(BeEmpty())
	})

	It("fails on horizontal loss, a missing curve and a fixed-rung regression", func() {
		got := Baseline{
			FixedRung:  FixedRung{Rate: 1000, CPUGigacycles: 2, MeanBytes: 1},
			Curves:     map[string]Fit{CurveCPUGigacycles: curves[CurveCPUGigacycles], CurveMemMean: curves[CurveMemMean]},
			Horizontal: []RungResult{{Loaders: 40, Rate: 8000, LossRatio: 0.001, SentEstimated: true}},
		}
		f, _ := CompareBaselines(base, got, 0.15, 0.25, 3)
		joined := strings.Join(f, "\n")
		Expect(f).To(HaveLen(3), joined)
		Expect(joined).To(ContainSubstring("cpuGigacycles"))
		Expect(joined).To(ContainSubstring("timeToConsumeMs: no curve"))
		Expect(joined).To(ContainSubstring("40 loaders"))
		Expect(joined).To(ContainSubstring("sent estimated"))
	})

	It("warns when the baseline lacks a curve", func() {
		b := base
		b.Curves = map[string]Fit{CurveCPUGigacycles: curves[CurveCPUGigacycles]}
		f, w := CompareBaselines(b, base, 0.15, 0.25, 3)
		Expect(f).To(BeEmpty())
		Expect(w).To(HaveLen(2))
	})
})

var _ = Describe("ComparisonReport", func() {
	It("names provenance and every metric", func() {
		b := Baseline{Node: "node-a", ProducedByCommit: "abc123", FixedRung: FixedRung{Rate: 1000, CPUGigacycles: 1}}
		out := ComparisonReport(b, Baseline{Node: "node-b", FixedRung: FixedRung{Rate: 1000, CPUGigacycles: 1.5}})
		for _, want := range []string{"commit=abc123", "node=node-a", "node=node-b", "fixed@1000 median cpuGigacycles", "+50.0%",
			"cpuGigacycles slope", "memMean residualVar", "timeToConsumeMs intercept"} {
			Expect(out).To(ContainSubstring(want))
		}
	})
})
