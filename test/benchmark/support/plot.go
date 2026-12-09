package support

import (
	"errors"
	"fmt"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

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
	p.Y.Tick.Marker = preciseTicks{}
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

// ReferenceGHz is the clock speed the CPU plot expresses cores at. The CPU
// curve is fitted in gigacycles (clock-independent); dividing by the load
// window and this fixed clock shows it as cores without changing its shape.
const ReferenceGHz = 3.5

// curveDisplay is how a fitted metric is shown on its plot: the values are
// multiplied by scale, which converts the stored unit to the plotted one.
type curveDisplay struct {
	title, yLabel string
	scale         float64
}

// displayFor returns the plot title, axis label and unit scale for metric.
// runDuration is the rung's emission window, used to express CPU work as
// cores. Unknown metrics are plotted unscaled.
func displayFor(metric string, runDuration time.Duration) curveDisplay {
	switch metric {
	case CurveCPUGigacycles:
		secs := runDuration.Seconds()
		return curveDisplay{
			title:  "Collector CPU vs loaders",
			yLabel: fmt.Sprintf("cores at %.1f GHz (CPU work / %.0f s load window)", ReferenceGHz, secs),
			scale:  1 / (secs * ReferenceGHz),
		}
	case CurveMemMean:
		return curveDisplay{title: "Collector memory (mean) vs loaders", yLabel: "MiB", scale: 1.0 / (1 << 20)}
	case CurveTimeToConsume:
		return curveDisplay{title: "Time to consume vs loaders", yLabel: "seconds", scale: 1.0 / 1000}
	default:
		return curveDisplay{title: metric + " vs loaders", yLabel: metric, scale: 1}
	}
}

// scaleFit converts a fit to plot units: the line, its residual spread and
// its points all scale linearly.
func scaleFit(f Fit, k float64) Fit {
	f.Slope *= k
	f.Intercept *= k
	f.ResidualStd *= k
	if f.Points != nil {
		pts := make([]Point, len(f.Points))
		for i, p := range f.Points {
			pts[i] = Point{X: p.X, Y: p.Y * k}
		}
		f.Points = pts
	}
	return f
}

// PlotCurves writes one PNG per fitted metric to
// PlotPath(artifactDir, suite, metric), overlaying base[metric] when present,
// in the display units of displayFor (runDuration is the rung emission
// window). It returns the paths written and any per-metric errors; callers
// warn on errors rather than failing.
func PlotCurves(artifactDir, suite string, rungs []RungResult, fits, base map[string]Fit, runDuration time.Duration) (paths []string, errs []error) {
	for _, m := range CurveMetrics {
		fit, ok := fits[m]
		if !ok {
			continue
		}
		d := displayFor(m, runDuration)
		var baseFit *Fit
		if b, ok := base[m]; ok {
			scaled := scaleFit(b, d.scale)
			baseFit = &scaled
		}
		xs, ys := CurvePoints(rungs, m)
		for i := range ys {
			ys[i] *= d.scale
		}
		path := PlotPath(artifactDir, suite, m)
		if err := PlotCurve(path, suite+": "+d.title, "loaders", d.yLabel, xs, ys, scaleFit(fit, d.scale), baseFit); err != nil {
			errs = append(errs, err)
			continue
		}
		paths = append(paths, path)
	}
	return paths, errs
}

// preciseTicks is gonum's default tick placement with labels printed to the
// precision of the tick step. The default labels round to a fixed number of
// significant digits, so on a narrow range two ticks could share a label
// (1.85 and 1.9 both shown as "1.9").
type preciseTicks struct{}

// Ticks implements plot.Ticker.
func (preciseTicks) Ticks(min, max float64) []plot.Tick {
	ticks := plot.DefaultTicks{}.Ticks(min, max)
	var major []float64
	for _, t := range ticks {
		if t.Label != "" {
			major = append(major, t.Value)
		}
	}
	decimals := 0
	if len(major) >= 2 {
		step := math.Abs(major[1] - major[0])
		if step > 0 && step < 1 {
			decimals = int(math.Ceil(-math.Log10(step) - 1e-9))
		}
	}
	for i := range ticks {
		if ticks[i].Label != "" {
			ticks[i].Label = strconv.FormatFloat(ticks[i].Value, 'f', decimals, 64)
		}
	}
	return ticks
}
