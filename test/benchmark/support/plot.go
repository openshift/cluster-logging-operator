package support

import (
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"

	"gonum.org/v1/plot"
	"gonum.org/v1/plot/plotter"
	"gonum.org/v1/plot/vg"
	"gonum.org/v1/plot/vg/draw"
)

var (
	plotWidth  = vg.Points(768)
	plotHeight = vg.Points(576)

	measuredColor = color.RGBA{R: 0x1f, G: 0x77, B: 0xb4, A: 0xff}
	baselineColor = color.RGBA{R: 0xd6, G: 0x27, B: 0x28, A: 0xff}
)

// PlotCurve writes a PNG at path showing the measured (xs, ys) points, the
// fitted line, and, when baseFit is non-nil, the baseline's fitted line as a
// dashed overlay. Parent directories are created. Plotting is a reporting
// aid: callers should warn on error, never fail a run.
func PlotCurve(path, title, xLabel, yLabel string, xs, ys []float64, fit Fit, baseFit *Fit) error {
	if len(xs) != len(ys) {
		return fmt.Errorf("plot %s: %d x values but %d y values", title, len(xs), len(ys))
	}
	if len(xs) == 0 {
		return errors.New("plot " + title + ": no points")
	}

	p := plot.New()
	p.Title.Text = title
	p.X.Label.Text = xLabel
	p.Y.Label.Text = yLabel
	p.Legend.Top = true
	p.Legend.Left = true
	p.Add(plotter.NewGrid())

	pts := make(plotter.XYs, len(xs))
	for i := range xs {
		pts[i] = plotter.XY{X: xs[i], Y: ys[i]}
	}
	scatter, err := plotter.NewScatter(pts)
	if err != nil {
		return fmt.Errorf("plot %s: %w", title, err)
	}
	scatter.Color = measuredColor
	scatter.Shape = draw.CircleGlyph{}
	scatter.Radius = vg.Points(4)
	p.Add(scatter)
	p.Legend.Add("measured", scatter)

	measuredLine := plotter.NewFunction(fit.At)
	measuredLine.Color = measuredColor
	measuredLine.Width = vg.Points(2)
	p.Add(measuredLine)
	p.Legend.Add(fmt.Sprintf("fit: slope %.4g, intercept %.4g", fit.Slope, fit.Intercept), measuredLine)

	if baseFit != nil {
		baseLine := plotter.NewFunction(baseFit.At)
		baseLine.Color = baselineColor
		baseLine.Width = vg.Points(2)
		baseLine.Dashes = []vg.Length{vg.Points(6), vg.Points(4)}
		p.Add(baseLine)
		p.Legend.Add(fmt.Sprintf("baseline: slope %.4g, intercept %.4g", baseFit.Slope, baseFit.Intercept), baseLine)
	}

	// Functions have no data range of their own: pad the x range around the
	// points and make sure both fitted lines fall inside the y range.
	minX, maxX := xs[0], xs[0]
	for _, x := range xs {
		minX, maxX = min(minX, x), max(maxX, x)
	}
	pad := (maxX - minX) * 0.05
	if pad == 0 {
		pad = 1
	}
	p.X.Min, p.X.Max = minX-pad, maxX+pad
	lines := []Fit{fit}
	if baseFit != nil {
		lines = append(lines, *baseFit)
	}
	for _, f := range lines {
		for _, x := range []float64{p.X.Min, p.X.Max} {
			y := f.At(x)
			p.Y.Min, p.Y.Max = min(p.Y.Min, y), max(p.Y.Max, y)
		}
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("plot %s: creating %s: %w", title, filepath.Dir(path), err)
	}
	if err := p.Save(plotWidth, plotHeight, path); err != nil {
		return fmt.Errorf("plot %s: saving %s: %w", title, path, err)
	}
	return nil
}

// curveLabels are the plot axis labels and titles per metric.
var curveLabels = map[string]struct{ title, yLabel string }{
	CurveCPUGigacycles: {"Collector CPU work (total per rung) vs loaders", "gigacycles (CPU-seconds x GHz)"},
	CurveMemMean:       {"Collector memory (mean) vs loaders", "bytes"},
	CurveTimeToConsume: {"Time to consume vs loaders", "milliseconds"},
}

// PlotCurves writes one PNG per fitted metric to
// PlotPath(artifactDir, suite, metric), overlaying base[metric] when present.
// It returns the paths written and any per-metric errors; callers warn on
// errors rather than failing.
func PlotCurves(artifactDir, suite string, rungs []RungResult, fits, base map[string]Fit) (paths []string, errs []error) {
	for _, m := range CurveMetrics {
		fit, ok := fits[m]
		if !ok {
			continue
		}
		var baseFit *Fit
		if b, ok := base[m]; ok {
			baseFit = &b
		}
		xs, ys := CurvePoints(rungs, m)
		path := PlotPath(artifactDir, suite, m)
		labels := curveLabels[m]
		if err := PlotCurve(path, suite+": "+labels.title, "loaders", labels.yLabel, xs, ys, fit, baseFit); err != nil {
			errs = append(errs, err)
			continue
		}
		paths = append(paths, path)
	}
	return paths, errs
}
