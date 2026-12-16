package support

import (
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gonum.org/v1/plot"
	"gonum.org/v1/plot/plotter"
	"gonum.org/v1/plot/vg"
	"gonum.org/v1/plot/vg/draw"
)

// nodePalette colors one series per node in the ladder graphs.
var nodePalette = []color.RGBA{
	{R: 0x1f, G: 0x77, B: 0xb4, A: 0xff},
	{R: 0xff, G: 0x7f, B: 0x0e, A: 0xff},
	{R: 0x2c, G: 0xa0, B: 0x2c, A: 0xff},
	{R: 0x94, G: 0x67, B: 0xbd, A: 0xff},
	{R: 0x8c, G: 0x56, B: 0x4b, A: 0xff},
	{R: 0xe3, G: 0x77, B: 0xc2, A: 0xff},
}

var referenceColor = color.RGBA{R: 0x7f, G: 0x7f, B: 0x7f, A: 0xff}

// shortNode trims a node name to its first DNS label.
func shortNode(node string) string {
	if i := strings.IndexByte(node, '.'); i > 0 {
		return node[:i]
	}
	return node
}

// rungsByNode groups rungs by node, each group sorted by rate, with the node
// names sorted for a stable order.
func rungsByNode(rungs []RungResult) (nodes []string, byNode map[string][]RungResult) {
	byNode = map[string][]RungResult{}
	for _, r := range rungs {
		byNode[r.Node] = append(byNode[r.Node], r)
	}
	for node, rs := range byNode {
		sort.SliceStable(rs, func(i, j int) bool { return rs[i].Rate < rs[j].Rate })
		byNode[node] = rs
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)
	return nodes, byNode
}

// LadderTable renders the single-container ladder as a markdown table: one
// row per rung, grouped by node and ordered by offered rate, with the
// delivered rate, loss, CPU (average cores over the emission window, at the
// node's clock), clock speed, gigacycles, memory and time-to-consume. The
// note column marks each node's ceiling, its first rung over maxLoss, and any
// rung whose loader sent noticeably less than offered.
func LadderTable(rungs []RungResult, ceilings map[string]int, maxLoss float64, runDuration time.Duration) string {
	var sb strings.Builder
	sb.WriteString("| Node | Offered (lps) | Sent | Received | Delivered (lps) | Loss | Cores | GHz | Gcycles | Mem (MiB) | Time to consume | Note |\n")
	sb.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	secs := runDuration.Seconds()
	nodes, byNode := rungsByNode(rungs)
	for _, node := range nodes {
		firstLoss := true
		for _, r := range byNode[node] {
			var notes []string
			if c, ok := ceilings[node]; ok && c == r.Rate {
				notes = append(notes, "ceiling")
			}
			if r.LossRatio > maxLoss && firstLoss {
				notes = append(notes, fmt.Sprintf("loss over %g%%", maxLoss*100))
				firstLoss = false
			}
			// Rate is the total across the rung's loaders.
			if offered := float64(r.Rate) * secs; offered > 0 && float64(r.Sent) < 0.99*offered {
				notes = append(notes, fmt.Sprintf("loader sent %.0f%% of offered", 100*float64(r.Sent)/offered))
			}
			gcycles := "n/a"
			if r.CPUMHz > 0 {
				gcycles = formatCPUSeconds(r.CPUGigacycles)
			}
			cores := "n/a"
			if r.CPUSeconds >= 0 && secs > 0 {
				cores = fmt.Sprintf("%.2f", r.CPUSeconds/secs)
			}
			fmt.Fprintf(&sb, "| %s | %s | %s | %s | %s | %.2f%% | %s | %s | %s | %.0f | %s | %s |\n",
				shortNode(node), thousands(r.Rate), thousands(r.Sent), thousands(r.Received),
				thousands(int(r.Throughput+0.5)), r.LossRatio*100, cores, formatGHz(r.CPUMHz),
				gcycles, r.Resources.MeanBytes/(1<<20),
				formatConsume(r.TimeToConsumeMs), strings.Join(notes, "; "))
		}
	}
	return sb.String()
}

// WriteLadderTable writes LadderTable to <dir>/benchmark/<suite>-ladder.md and
// returns the path.
func WriteLadderTable(dir, suite string, rungs []RungResult, ceilings map[string]int, maxLoss float64, runDuration time.Duration) (string, error) {
	path := filepath.Join(dir, "benchmark", suite+"-ladder.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	return path, os.WriteFile(path, []byte(LadderTable(rungs, ceilings, maxLoss, runDuration)), 0o644)
}

// thousands formats n with comma separators.
func thousands(n int) string {
	s := fmt.Sprintf("%d", n)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

// ladderSeries is one node's line on a ladder graph.
type ladderSeries struct {
	label string
	pts   plotter.XYs
}

// PlotLadder writes three graphs of the single-container ladder, one line
// per node with its ceiling in the legend, to PlotPath(artifactDir, suite,
// ...):
//
//   - ladder-loss: loss % against offered rate, with the loss threshold, so
//     the rate where the ladder backs off is visible;
//   - ladder-throughput: delivered against offered rate, with the ideal
//     delivered = offered line, so the point where throughput flattens is
//     visible;
//   - ladder-cpu: average collector cores over the emission window (at the
//     node's clock) against offered rate, to see whether CPU ran out there.
//
// Rungs without CPU are left out of the CPU graph. Errors are per graph;
// callers warn rather than fail.
func PlotLadder(artifactDir, suite string, rungs []RungResult, ceilings map[string]int, maxLoss float64, runDuration time.Duration) (paths []string, errs []error) {
	if len(rungs) == 0 {
		return nil, []error{errors.New("ladder plots: no rungs")}
	}
	secs := runDuration.Seconds()
	nodes, byNode := rungsByNode(rungs)
	bounded := ComputeNodeCeilingBounded(rungs, maxLoss)
	label := func(node string) string {
		c := ceilings[node]
		if bounded[node] {
			return fmt.Sprintf("%s (ceiling %s lps)", shortNode(node), thousands(c))
		}
		return fmt.Sprintf("%s (no loss up to %s lps)", shortNode(node), thousands(c))
	}
	build := func(y func(RungResult) (float64, bool)) []ladderSeries {
		var out []ladderSeries
		for _, node := range nodes {
			s := ladderSeries{label: label(node)}
			for _, r := range byNode[node] {
				if v, ok := y(r); ok {
					s.pts = append(s.pts, plotter.XY{X: float64(r.Rate), Y: v})
				}
			}
			if len(s.pts) > 0 {
				out = append(out, s)
			}
		}
		return out
	}
	minRate, maxRate := float64(rungs[0].Rate), float64(rungs[0].Rate)
	for _, r := range rungs {
		minRate, maxRate = min(minRate, float64(r.Rate)), max(maxRate, float64(r.Rate))
	}

	type graph struct {
		metric, title, yLabel string
		series                []ladderSeries
		ref                   func(x float64) float64
		refLabel              string
	}
	graphs := []graph{
		{
			metric: "ladder-loss", title: "Single-loader ladder: loss vs offered rate", yLabel: "records lost (%)",
			series: build(func(r RungResult) (float64, bool) { return r.LossRatio * 100, true }),
			ref:    func(float64) float64 { return maxLoss * 100 }, refLabel: fmt.Sprintf("loss threshold %g%%", maxLoss*100),
		},
		{
			metric: "ladder-throughput", title: "Single-loader ladder: delivered vs offered rate", yLabel: "delivered (records/s)",
			series: build(func(r RungResult) (float64, bool) { return r.Throughput, true }),
			ref:    func(x float64) float64 { return x }, refLabel: "delivered = offered",
		},
		{
			metric: "ladder-cpu", title: "Single-loader ladder: collector CPU vs offered rate",
			yLabel: fmt.Sprintf("cores (CPU-seconds / %.0f s load window, node clock)", secs),
			series: build(func(r RungResult) (float64, bool) {
				if r.CPUSeconds < 0 || secs <= 0 {
					return 0, false
				}
				return r.CPUSeconds / secs, true
			}),
		},
	}
	for _, g := range graphs {
		path := PlotPath(artifactDir, suite, g.metric)
		if err := plotLadderGraph(path, g.title, g.yLabel, g.series, g.ref, g.refLabel, minRate, maxRate); err != nil {
			errs = append(errs, err)
			continue
		}
		paths = append(paths, path)
	}
	return paths, errs
}

func plotLadderGraph(path, title, yLabel string, series []ladderSeries, ref func(float64) float64, refLabel string, minX, maxX float64) error {
	if len(series) == 0 {
		return fmt.Errorf("plot %s: no points", title)
	}
	p := plot.New()
	p.Title.Text = title
	p.X.Label.Text = "offered rate (records/s)"
	p.Y.Label.Text = yLabel
	p.Y.Tick.Marker = preciseTicks{}
	p.Legend.Top = true
	p.Legend.Left = true
	p.Add(plotter.NewGrid())

	for i, s := range series {
		c := nodePalette[i%len(nodePalette)]
		line, points, err := plotter.NewLinePoints(s.pts)
		if err != nil {
			return fmt.Errorf("plot %s: %w", title, err)
		}
		line.Color = c
		line.Width = vg.Points(2)
		points.Color = c
		points.Shape = draw.CircleGlyph{}
		points.Radius = vg.Points(4)
		p.Add(line, points)
		p.Legend.Add(s.label, line, points)
	}
	pad := (maxX - minX) * 0.05
	if pad == 0 {
		pad = 1
	}
	p.X.Min, p.X.Max = minX-pad, maxX+pad
	if ref != nil {
		fn := plotter.NewFunction(ref)
		fn.Color = referenceColor
		fn.Width = vg.Points(1.5)
		fn.Dashes = []vg.Length{vg.Points(6), vg.Points(4)}
		p.Add(fn)
		p.Legend.Add(refLabel, fn)
		for _, x := range []float64{p.X.Min, p.X.Max} {
			y := ref(x)
			p.Y.Min, p.Y.Max = min(p.Y.Min, y), max(p.Y.Max, y)
		}
	}
	p.Y.Min = min(p.Y.Min, 0)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("plot %s: creating %s: %w", title, filepath.Dir(path), err)
	}
	if err := p.Save(plotWidth, plotHeight, path); err != nil {
		return fmt.Errorf("plot %s: saving %s: %w", title, path, err)
	}
	return nil
}
