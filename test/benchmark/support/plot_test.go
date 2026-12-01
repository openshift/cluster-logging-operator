package support

import (
	"image/png"
	"os"
	"path/filepath"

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
		paths, perrs := PlotCurves(dir, "regression", rungs, fits, map[string]Fit{CurveCPUGigacycles: fits[CurveCPUGigacycles]})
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
