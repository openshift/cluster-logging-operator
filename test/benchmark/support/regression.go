package support

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// Curve metric names: the keys of Baseline.Curves and the <metric> part of
// plot file names.
const (
	// CurveCPUGigacycles is the collector's total CPU work per rung, in
	// billions of cycles: CPU-seconds from loader release until the receiver
	// drained, times the node's clock speed in GHz. Total CPU (rather than
	// mean cores over the emission window) counts work done after the
	// loaders stop. Scaling by clock speed makes nodes of one instance type
	// comparable when they run at different turbo frequencies.
	CurveCPUGigacycles = "cpuGigacycles"
	CurveMemMean       = "memMean"
	CurveTimeToConsume = "timeToConsumeMs"
)

// CurveMetrics lists the fitted metrics in report order.
var CurveMetrics = []string{CurveCPUGigacycles, CurveMemMean, CurveTimeToConsume}

var (
	// ErrTooFewPoints is returned by FitTheilSen for fewer than two points.
	ErrTooFewPoints = errors.New("theil-sen fit needs at least two points")
	// ErrConstantX is returned by FitTheilSen when every x is identical, so no
	// slope is defined.
	ErrConstantX = errors.New("theil-sen fit needs at least two distinct x values")
)

// Point is one (x, y) observation of a fitted curve.
type Point struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Fit is a Theil–Sen line fit y = Slope*x + Intercept. ResidualStd is the
// root-mean-square of the residuals around that line (a dispersion measure
// about the robust line, not about the residual mean). N is the number of
// points fitted; Points are the observations themselves, kept so a baseline
// can be re-plotted and reviewed.
type Fit struct {
	Slope       float64 `json:"slope"`
	Intercept   float64 `json:"intercept"`
	ResidualStd float64 `json:"residualStd"`
	N           int     `json:"n"`
	Points      []Point `json:"points,omitempty"`
}

// ResidualVar is the residual variance (ResidualStd squared).
func (f Fit) ResidualVar() float64 { return f.ResidualStd * f.ResidualStd }

// At evaluates the fitted line at x.
func (f Fit) At(x float64) float64 { return f.Slope*x + f.Intercept }

// FitTheilSen fits a line with the Theil–Sen estimator: the slope is the
// median of the slopes over every pair of points with distinct x (pairs with
// equal x are skipped), and the intercept is the median of y - slope*x.
//
// Degenerate input returns an error and a Fit carrying only N:
// fewer than two points (ErrTooFewPoints), every x identical (ErrConstantX),
// or mismatched slice lengths. Callers must treat an error as "no curve"
// rather than as a flat line.
func FitTheilSen(xs, ys []float64) (Fit, error) {
	if len(xs) != len(ys) {
		return Fit{}, fmt.Errorf("theil-sen fit: %d x values but %d y values", len(xs), len(ys))
	}
	n := len(xs)
	if n < 2 {
		return Fit{N: n}, ErrTooFewPoints
	}
	slopes := make([]float64, 0, n*(n-1)/2)
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if dx := xs[j] - xs[i]; dx != 0 {
				slopes = append(slopes, (ys[j]-ys[i])/dx)
			}
		}
	}
	if len(slopes) == 0 {
		return Fit{N: n}, ErrConstantX
	}
	slope := median(slopes)

	offsets := make([]float64, n)
	for i := range xs {
		offsets[i] = ys[i] - slope*xs[i]
	}
	intercept := median(offsets)

	var sumSq float64
	points := make([]Point, n)
	for i := range xs {
		r := ys[i] - (slope*xs[i] + intercept)
		sumSq += r * r
		points[i] = Point{X: xs[i], Y: ys[i]}
	}
	return Fit{
		Slope:       slope,
		Intercept:   intercept,
		ResidualStd: math.Sqrt(sumSq / float64(n)),
		N:           n,
		Points:      points,
	}, nil
}

// median returns the median of vs (the mean of the two middle values for an
// even count) without modifying vs. It returns 0 for an empty slice.
func median(vs []float64) float64 {
	if len(vs) == 0 {
		return 0
	}
	s := append([]float64(nil), vs...)
	sort.Float64s(s)
	mid := len(s) / 2
	if len(s)%2 == 1 {
		return s[mid]
	}
	return (s[mid-1] + s[mid]) / 2
}

// FixedRung is the fixed-load per-event cost: medians over repeated rungs at
// one rate and loader.
type FixedRung struct {
	Rate int `json:"rate"`
	Reps int `json:"reps"`
	// MeanCores and MeanBytes are the medians of the repetitions' mean
	// collector CPU (cores) and memory (bytes).
	MeanCores float64 `json:"meanCores"`
	MeanBytes float64 `json:"meanBytes"`
	// CPUSeconds, CPUMHz and CPUGigacycles are medians over the repetitions
	// that measured them; CPUSecondsUnavailable (or CPUMHzUnavailable) when
	// none did. The gate compares CPUGigacycles.
	CPUSeconds    float64 `json:"cpuSeconds"`
	CPUMHz        float64 `json:"cpuMHz"`
	CPUGigacycles float64 `json:"cpuGigacycles"`
	// TimeToConsumeMs is the median over repetitions that fully drained; -1
	// when none did.
	TimeToConsumeMs int64 `json:"timeToConsumeMs"`
	// LossRatio is the worst (maximum) loss over the repetitions; the
	// expectation is zero.
	LossRatio   float64      `json:"lossRatio"`
	Repetitions []RungResult `json:"repetitions,omitempty"`
}

// MedianFixedRung reduces repeated rungs to a FixedRung.
func MedianFixedRung(rate int, reps []RungResult) FixedRung {
	f := FixedRung{Rate: rate, Reps: len(reps), TimeToConsumeMs: -1, CPUSeconds: CPUSecondsUnavailable,
		CPUMHz: CPUMHzUnavailable, CPUGigacycles: CPUSecondsUnavailable, Repetitions: reps}
	var cores, bytes, ttc, cpuSec, mhz, gcyc []float64
	for _, r := range reps {
		cores = append(cores, r.Resources.MeanCores)
		bytes = append(bytes, r.Resources.MeanBytes)
		if r.CPUSeconds >= 0 {
			cpuSec = append(cpuSec, r.CPUSeconds)
		}
		if r.CPUMHz > 0 {
			mhz = append(mhz, r.CPUMHz)
		}
		if r.CPUGigacycles >= 0 {
			gcyc = append(gcyc, r.CPUGigacycles)
		}
		if r.TimeToConsumeMs >= 0 {
			ttc = append(ttc, float64(r.TimeToConsumeMs))
		}
		f.LossRatio = math.Max(f.LossRatio, r.LossRatio)
	}
	f.MeanCores = median(cores)
	f.MeanBytes = median(bytes)
	if len(cpuSec) > 0 {
		f.CPUSeconds = median(cpuSec)
	}
	if len(mhz) > 0 {
		f.CPUMHz = median(mhz)
	}
	if len(gcyc) > 0 {
		f.CPUGigacycles = median(gcyc)
	}
	if len(ttc) > 0 {
		f.TimeToConsumeMs = int64(math.Round(median(ttc)))
	}
	return f
}

// CurvePoints extracts (loaders, metric) points from rungs. Rungs whose
// timeToConsumeMs or cpuGigacycles is negative (never fully drained, or CPU or
// clock speed unreadable) are skipped for that metric. An unknown metric yields no points.
func CurvePoints(rungs []RungResult, metric string) (xs, ys []float64) {
	for _, r := range rungs {
		var y float64
		switch metric {
		case CurveCPUGigacycles:
			if r.CPUGigacycles < 0 {
				continue
			}
			y = r.CPUGigacycles
		case CurveMemMean:
			y = r.Resources.MeanBytes
		case CurveTimeToConsume:
			if r.TimeToConsumeMs < 0 {
				continue
			}
			y = float64(r.TimeToConsumeMs)
		default:
			return nil, nil
		}
		xs = append(xs, float64(r.Loaders))
		ys = append(ys, y)
	}
	return xs, ys
}

// FitCurves fits every metric in CurveMetrics against loader count. Metrics
// that cannot be fitted are returned in errs, keyed by metric, and are absent
// from fits.
func FitCurves(rungs []RungResult) (fits map[string]Fit, errs map[string]error) {
	fits, errs = map[string]Fit{}, map[string]error{}
	for _, m := range CurveMetrics {
		xs, ys := CurvePoints(rungs, m)
		f, err := FitTheilSen(xs, ys)
		if err != nil {
			errs[m] = err
			continue
		}
		fits[m] = f
	}
	return fits, errs
}

// Baseline is the committed regression baseline artifact.
type Baseline struct {
	GeneratedAt time.Time `json:"generatedAt"`
	// Node is the comma-separated, sorted set of nodes the collector pods ran
	// on while the baseline was measured.
	Node             string `json:"node"`
	ClusterVersion   string `json:"clusterVersion"`
	ProducedByCommit string `json:"producedByCommit"`
	Seed             int64  `json:"seed"`
	// RunDuration is the per-rung emission window, as a Go duration string.
	RunDuration string `json:"runDuration"`
	// Ceiling is the measured single-container ceiling (lps). SweepRate is
	// the aggregate rate the horizontal sweep divided: the ceiling backed off
	// by BENCHMARK_SWEEP_SAFETY. Gate runs sweep at SweepRate.
	Ceiling   int `json:"ceiling"`
	SweepRate int `json:"sweepRate,omitempty"`
	// MessageBytes is the approximate log line size the payload was padded
	// to; 0 (including baselines recorded before padding) means unpadded.
	MessageBytes int   `json:"messageBytes"`
	LoaderCounts []int `json:"loaderCounts"`
	// SweepOrderSeed and SweepOrder record the shuffled order the sweep ran
	// in (replay with BENCHMARK_ORDER_SEED). Horizontal is stored sorted by
	// loader count for readable diffs.
	SweepOrderSeed int64          `json:"sweepOrderSeed"`
	SweepOrder     []int          `json:"sweepOrder"`
	FixedRung      FixedRung      `json:"fixedRung"`
	Curves         map[string]Fit `json:"curves"`
	// Horizontal holds the raw sweep rungs the curves were fitted from.
	Horizontal []RungResult `json:"horizontal,omitempty"`
}

// Write stores the baseline as indented JSON at path, creating parent
// directories as needed.
func (b Baseline) Write(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Dir(path), err)
	}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding baseline: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// LoadBaseline reads a baseline written by Baseline.Write.
func LoadBaseline(path string) (Baseline, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Baseline{}, fmt.Errorf("reading baseline: %w", err)
	}
	var b Baseline
	if err := json.Unmarshal(data, &b); err != nil {
		return Baseline{}, fmt.Errorf("decoding baseline %s: %w", path, err)
	}
	return b, nil
}

// CompareFixed checks the measured fixed rung against the baseline. A metric
// fails when it exceeds baseline x (1 + tol); improvements never fail. Any
// measured loss fails. A non-positive baseline value cannot anchor a
// tolerance and is reported as a failure.
func CompareFixed(baseline, measured FixedRung, tol float64) []string {
	var failures []string
	check := func(name, unit string, scale, base, got float64) {
		if base <= 0 {
			failures = append(failures, fmt.Sprintf("fixed rung %s: baseline value %.4g is not positive; regenerate the baseline", name, base))
			return
		}
		limit := base * (1 + tol)
		if got > limit {
			failures = append(failures, fmt.Sprintf("fixed rung %s: median %.4g%s exceeds baseline %.4g%s by %+.1f%% (limit %+.1f%%, max %.4g%s)",
				name, got*scale, unit, base*scale, unit, (got/base-1)*100, tol*100, limit*scale, unit))
		}
	}
	if measured.CPUGigacycles < 0 {
		failures = append(failures, "fixed rung cpuGigacycles: not measured in any repetition (cpu counter or clock speed unreadable); check metrics access")
	} else {
		check("cpuGigacycles", " Gcycles", 1, baseline.CPUGigacycles, measured.CPUGigacycles)
	}
	check("meanBytes", " MiB", 1.0/(1<<20), baseline.MeanBytes, measured.MeanBytes)
	if measured.LossRatio > 0 {
		failures = append(failures, fmt.Sprintf("fixed rung at %d lps: loss %.4f%% (worst repetition); zero loss is required",
			measured.Rate, measured.LossRatio*100))
	}
	return failures
}

// CurveResolution is the smallest meaningful change per metric, in the
// metric's own units: 3.5 gigacycles of CPU work (about one CPU-second at 3.5 GHz, roughly 0.5%
// of a 12k lps rung),
// 1 MiB of memory, and one 1s poll of time-to-consume (1000 ms). It is the
// noise floor CompareCurve applies when the baseline's own residual spread is
// smaller (including zero). Unknown metrics have no resolution floor.
var CurveResolution = map[string]float64{
	CurveCPUGigacycles: 3.5,
	CurveMemMean:       1 << 20,
	CurveTimeToConsume: 1000,
}

// SlopeNoiseK scales the slope noise floor: a new slope may always exceed the
// baseline slope by enough to move the line SlopeNoiseK noise units across the
// swept loader range.
var SlopeNoiseK = 1.0

// curveNoiseFloors returns the absolute floors CompareCurve applies on top of
// the relative tolerances, so near-flat or noise-free baselines (slope ~0,
// residualStd ~0, e.g. timeToConsumeMs quantized to 1s polls at constant
// aggregate load) do not fail on any noise at all.
//
// The noise unit is sigma = max(base.ResidualStd, CurveResolution[name]).
// slopeFloor = SlopeNoiseK x sigma / (x span of the baseline points): the slope
// that moves the line one noise unit across the sweep (0 when the baseline has
// no x span). varFloor = CurveResolution[name]^2: residual spread within one
// resolution unit always passes.
func curveNoiseFloors(name string, base Fit) (slopeFloor, varFloor float64) {
	res := CurveResolution[name]
	sigma := math.Max(base.ResidualStd, res)
	if len(base.Points) > 0 {
		lo, hi := base.Points[0].X, base.Points[0].X
		for _, p := range base.Points {
			lo, hi = math.Min(lo, p.X), math.Max(hi, p.X)
		}
		if span := hi - lo; span > 0 {
			slopeFloor = SlopeNoiseK * sigma / span
		}
	}
	return slopeFloor, res * res
}

// CompareCurve checks a newly fitted curve against its baseline fit.
//
// Failures:
//   - slope above max(base.Slope + |base.Slope| x slopeTol, base.Slope + slopeFloor).
//     The relative term equals the spec's slope_base x (1 + tol) for a positive
//     baseline slope and is still "worse by tol" for a negative one; the
//     floor term keeps a ~0 baseline slope from failing any positive slope.
//   - residual variance above max(base variance x varTol, varFloor); the floor
//     keeps a ~0 baseline spread from failing any noise.
//
// See curveNoiseFloors for the floors.
//
// Warnings: an intercept shift larger than |base.Intercept| x slopeTol, and a
// point-count mismatch. Intercept shifts never fail: they cannot distinguish
// environmental drift from per-event cost (the fixed rung owns that).
func CompareCurve(name string, base, cur Fit, slopeTol, varTol float64) (failures []string, warnings []string) {
	slopeFloor, varFloor := curveNoiseFloors(name, base)
	slopeLimit := math.Max(base.Slope+math.Abs(base.Slope)*slopeTol, base.Slope+slopeFloor)
	if cur.Slope > slopeLimit {
		failures = append(failures, fmt.Sprintf("%s slope: %.4g per loader, baseline %.4g (limit %.4g: tolerance %.0f%%, noise floor +%.4g)",
			name, cur.Slope, base.Slope, slopeLimit, slopeTol*100, slopeFloor))
	}
	varLimit := math.Max(base.ResidualVar()*varTol, varFloor)
	if cur.ResidualVar() > varLimit {
		failures = append(failures, fmt.Sprintf("%s residual variance: %.4g (std %.4g), baseline %.4g (std %.4g); limit %.4g (%.4gx, noise floor %.4g)",
			name, cur.ResidualVar(), cur.ResidualStd, base.ResidualVar(), base.ResidualStd, varLimit, varTol, varFloor))
	}
	if shift := cur.Intercept - base.Intercept; math.Abs(shift) > math.Abs(base.Intercept)*slopeTol {
		warnings = append(warnings, fmt.Sprintf("%s intercept shifted %+.4g: %.4g vs baseline %.4g (environmental drift or per-event cost; see the fixed-rung check)",
			name, shift, cur.Intercept, base.Intercept))
	}
	if cur.N != base.N {
		warnings = append(warnings, fmt.Sprintf("%s fitted %d points, baseline fitted %d", name, cur.N, base.N))
	}
	return failures, warnings
}

// CompareBaselines runs the full gate: the fixed rung, every baseline curve,
// and zero loss at every horizontal loader count. A metric with a baseline
// curve but no measured curve fails.
func CompareBaselines(base, got Baseline, tol, slopeTol, varTol float64) (failures []string, warnings []string) {
	failures = append(failures, CompareFixed(base.FixedRung, got.FixedRung, tol)...)
	for _, m := range CurveMetrics {
		bf, ok := base.Curves[m]
		if !ok {
			warnings = append(warnings, fmt.Sprintf("%s: baseline has no curve; not gated", m))
			continue
		}
		nf, ok := got.Curves[m]
		if !ok {
			failures = append(failures, fmt.Sprintf("%s: no curve could be fitted from this run", m))
			continue
		}
		f, w := CompareCurve(m, bf, nf, slopeTol, varTol)
		failures = append(failures, f...)
		warnings = append(warnings, w...)
	}
	failures = append(failures, HorizontalLossFailures(got.Horizontal)...)
	return failures, warnings
}

// HorizontalLossFailures returns one failure per sweep rung with any loss: the
// regression gate requires zero loss at every loader count.
func HorizontalLossFailures(rungs []RungResult) []string {
	var failures []string
	for _, r := range rungs {
		if r.LossRatio > 0 {
			est := ""
			if r.SentEstimated {
				est = " (sent estimated: loss likely overstated)"
			}
			failures = append(failures, fmt.Sprintf("horizontal %d loaders at %d lps: loss %.4f%%%s; zero loss is required",
				r.Loaders, r.Rate, r.LossRatio*100, est))
		}
	}
	return failures
}

// ComparisonReport renders baseline vs current values as a table, headed by
// the baseline's provenance so failures can be triaged against the node and
// commit that produced it.
func ComparisonReport(base, got Baseline) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "baseline: commit=%s node=%s cluster=%s generated=%s ceiling=%d loaders=%v\n",
		base.ProducedByCommit, base.Node, base.ClusterVersion, base.GeneratedAt.Format(time.RFC3339), base.Ceiling, base.LoaderCounts)
	fmt.Fprintf(&sb, "current:  commit=%s node=%s cluster=%s ceiling=%d loaders=%v\n",
		got.ProducedByCommit, got.Node, got.ClusterVersion, got.Ceiling, got.LoaderCounts)
	tw := tabwriter.NewWriter(&sb, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "Metric\tBaseline\tCurrent\tChange")
	row := func(name string, b, c float64) {
		change := "n/a"
		if b != 0 {
			change = fmt.Sprintf("%+.1f%%", (c/b-1)*100)
		}
		fmt.Fprintf(tw, "%s\t%.4g\t%.4g\t%s\n", name, b, c, change)
	}
	bf, gf := base.FixedRung, got.FixedRung
	row(fmt.Sprintf("fixed@%d median cpuGigacycles", bf.Rate), bf.CPUGigacycles, gf.CPUGigacycles)
	row(fmt.Sprintf("fixed@%d median cpuSeconds", bf.Rate), bf.CPUSeconds, gf.CPUSeconds)
	row(fmt.Sprintf("fixed@%d median cpuMHz", bf.Rate), bf.CPUMHz, gf.CPUMHz)
	row(fmt.Sprintf("fixed@%d median meanMiB", bf.Rate), bf.MeanBytes/(1<<20), gf.MeanBytes/(1<<20))
	row(fmt.Sprintf("fixed@%d median timeToConsumeMs", bf.Rate), float64(bf.TimeToConsumeMs), float64(gf.TimeToConsumeMs))
	row(fmt.Sprintf("fixed@%d worst loss", bf.Rate), bf.LossRatio, gf.LossRatio)
	for _, m := range CurveMetrics {
		b, c := base.Curves[m], got.Curves[m]
		row(m+" slope", b.Slope, c.Slope)
		row(m+" intercept", b.Intercept, c.Intercept)
		row(m+" residualVar", b.ResidualVar(), c.ResidualVar())
	}
	// Flush errors cannot occur: the writer targets an in-memory builder.
	_ = tw.Flush()
	return sb.String()
}
