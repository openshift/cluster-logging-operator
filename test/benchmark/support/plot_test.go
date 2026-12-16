package support

import (
	"image/png"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("PlotCurve", func() {
	xs := []float64{10, 20, 30, 40}
	ys := []float64{1.1, 1.9, 3.2, 3.9}
	fit := Fit{Slope: 0.1, Intercept: 0.05, N: 4}

	DescribeTable("writes a decodable PNG, creating directories",
		func(base *Fit) {
			path := filepath.Join(GinkgoT().TempDir(), "benchmark", "regression-cpuGigacycles.png")
			Expect(PlotCurve(path, "cpu", "loaders", "cores", xs, ys, fit, base)).To(Succeed())
			f, err := os.Open(path)
			Expect(err).ToNot(HaveOccurred())
			defer f.Close()
			_, err = png.Decode(f)
			Expect(err).ToNot(HaveOccurred())
		},
		Entry("without baseline", nil),
		Entry("with baseline overlay", &Fit{Slope: 0.08, Intercept: 0.2, N: 4}),
	)

	It("handles a single x value", func() {
		path := filepath.Join(GinkgoT().TempDir(), "one.png")
		Expect(PlotCurve(path, "t", "x", "y", []float64{5}, []float64{1}, Fit{}, nil)).To(Succeed())
	})

	It("errors on no points or mismatched input", func() {
		dir := GinkgoT().TempDir()
		Expect(PlotCurve(filepath.Join(dir, "a.png"), "t", "x", "y", nil, nil, fit, nil)).ToNot(Succeed())
		Expect(PlotCurve(filepath.Join(dir, "b.png"), "t", "x", "y", xs, ys[:2], fit, nil)).ToNot(Succeed())
	})

	It("errors when the directory cannot be created", func() {
		dir := GinkgoT().TempDir()
		blocker := filepath.Join(dir, "file")
		Expect(os.WriteFile(blocker, nil, 0o644)).To(Succeed())
		Expect(PlotCurve(filepath.Join(blocker, "sub", "c.png"), "t", "x", "y", xs, ys, fit, nil)).ToNot(Succeed())
	})
})

var _ = Describe("PlotCurves", func() {
	It("plots every fitted metric with the baseline overlay", func() {
		rungs := []RungResult{
			{Loaders: 10, Resources: ResourceStats{MeanBytes: 100}, CPUGigacycles: 100, TimeToConsumeMs: 1000},
			{Loaders: 20, Resources: ResourceStats{MeanBytes: 210}, CPUGigacycles: 200, TimeToConsumeMs: 2100},
			{Loaders: 30, Resources: ResourceStats{MeanBytes: 300}, CPUGigacycles: 310, TimeToConsumeMs: 2900},
		}
		fits, errs := FitCurves(rungs)
		Expect(errs).To(BeEmpty())
		dir := GinkgoT().TempDir()
		paths, perrs := PlotCurves(dir, "regression", rungs, fits, map[string]Fit{CurveCPUGigacycles: fits[CurveCPUGigacycles]}, 2*time.Minute)
		Expect(perrs).To(BeEmpty())
		Expect(paths).To(ConsistOf(
			PlotPath(dir, "regression", CurveCPUGigacycles),
			PlotPath(dir, "regression", CurveMemMean),
			PlotPath(dir, "regression", CurveTimeToConsume),
		))
		for _, p := range paths {
			Expect(p).To(BeAnExistingFile())
		}
	})
})

var _ = Describe("plot display units", func() {
	It("shows cpu work as cores at the reference clock over the load window", func() {
		// 840 gigacycles over a 120s window at 3.5 GHz is 2 cores.
		d := displayFor(CurveCPUGigacycles, 2*time.Minute)
		Expect(840 * d.scale).To(BeNumerically("~", 2.0, 1e-9))
		Expect(d.yLabel).To(And(ContainSubstring("cores"), ContainSubstring("3.5 GHz"), ContainSubstring("120 s")))
	})

	It("shows memory in MiB and time-to-consume in seconds", func() {
		Expect(float64(512<<20) * displayFor(CurveMemMean, time.Minute).scale).To(BeNumerically("~", 512, 1e-9))
		Expect(displayFor(CurveMemMean, time.Minute).yLabel).To(Equal("MiB"))
		Expect(150000 * displayFor(CurveTimeToConsume, time.Minute).scale).To(BeNumerically("~", 150, 1e-9))
		Expect(displayFor(CurveTimeToConsume, time.Minute).yLabel).To(Equal("seconds"))
	})

	It("scales a fit's line and points together", func() {
		f := scaleFit(Fit{Slope: 2, Intercept: 100, ResidualStd: 4, N: 2, Points: []Point{{10, 120}, {20, 140}}}, 0.5)
		Expect(f).To(Equal(Fit{Slope: 1, Intercept: 50, ResidualStd: 2, N: 2, Points: []Point{{10, 60}, {20, 70}}}))
	})
})

var _ = Describe("preciseTicks", func() {
	labels := func(min, max float64) []string {
		var out []string
		for _, t := range (preciseTicks{}).Ticks(min, max) {
			if t.Label != "" {
				out = append(out, t.Label)
			}
		}
		return out
	}

	It("labels every major tick distinctly on a narrow range", func() {
		got := labels(1.78, 1.92)
		Expect(got).ToNot(BeEmpty())
		seen := map[string]bool{}
		for _, l := range got {
			Expect(seen).ToNot(HaveKey(l), "duplicate tick label %q in %v", l, got)
			seen[l] = true
		}
	})

	It("uses plain integers for whole-number steps", func() {
		for _, l := range labels(500, 700) {
			Expect(l).ToNot(ContainSubstring("e+"))
			Expect(l).ToNot(ContainSubstring("."))
		}
	})
})
