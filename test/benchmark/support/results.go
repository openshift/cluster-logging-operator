package support

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// ResourceStats summarizes the resource usage observed for a rung. Cores are
// CPU cores in use; bytes are memory in bytes.
type ResourceStats struct {
	Samples   int     `json:"samples"`
	MeanCores float64 `json:"meanCores"`
	PeakCores float64 `json:"peakCores"`
	MeanBytes float64 `json:"meanBytes"`
	PeakBytes float64 `json:"peakBytes"`
	Source    string  `json:"source"`
}

// RungResult is the outcome of driving one offered rate with a given number of
// loaders.
type RungResult struct {
	Loaders int `json:"loaders"`
	Rate    int `json:"rate"`
	Sent    int `json:"sent"`
	// SentEstimated is true when at least one loader's emitted count could not
	// be read and rate x duration was used instead (an overestimate: loss for
	// this rung is likely overstated).
	SentEstimated bool          `json:"sentEstimated"`
	Received      int           `json:"received"`
	Throughput    float64       `json:"throughput"`
	LossRatio     float64       `json:"lossRatio"`
	Resources     ResourceStats `json:"resources"`
	// TimeToConsumeMs is the wall-clock from loader release until the
	// receiver's unique-sequence count reached Sent; TimeToConsumeUnreached
	// (-1) when it never did within the drain timeout.
	TimeToConsumeMs int64 `json:"timeToConsumeMs"`
	// CPUSeconds is the collector's total CPU use from loader release until
	// the receiver finished draining, from the cAdvisor counter delta.
	// CPUSecondsUnavailable (-1) when the counter could not be read.
	CPUSeconds float64 `json:"cpuSeconds"`
	// CPUMHz is the node's mean clock speed over the emission window, from
	// /proc/cpuinfo; CPUMHzUnavailable (-1) when it could not be read.
	CPUMHz float64 `json:"cpuMHz"`
	// CPUGigacycles is CPUSeconds x GHz: the CPU work in billions of cycles,
	// comparable across nodes running at different clock speeds.
	// CPUSecondsUnavailable (-1) when either input is unavailable.
	CPUGigacycles float64 `json:"cpuGigacycles"`
	// Namespace, Pod, ReleasedAt and DrainedAt locate the rung in Prometheus
	// history, so its CPU can be read again later if the first read failed.
	Namespace  string    `json:"namespace,omitempty"`
	Pod        string    `json:"pod,omitempty"`
	ReleasedAt time.Time `json:"releasedAt"`
	DrainedAt  time.Time `json:"drainedAt"`
	// Node is the node the collector pod ran on, when known.
	Node string `json:"node,omitempty"`
}

// SuiteResult is the artifact written by a benchmark suite.
type SuiteResult struct {
	Suite          string       `json:"suite"`
	Timestamp      time.Time    `json:"timestamp"`
	Seed           int64        `json:"seed"`
	ClusterVersion string       `json:"clusterVersion"`
	Rungs          []RungResult `json:"rungs"`
	Ceiling        int          `json:"ceiling"`
	// MessageBytes is the approximate rendered log line size the payload was
	// padded to (BENCHMARK_MESSAGE_BYTES); 0 means unpadded.
	MessageBytes int `json:"messageBytes"`
	// SweepRate is the total rate a horizontal sweep ran at: Ceiling backed
	// off by BENCHMARK_SWEEP_SAFETY. Zero for the single-container ladder.
	SweepRate int `json:"sweepRate,omitempty"`
	// NodeCeilings is each node's own ladder ceiling (singlecontainer, one
	// ladder per node); Ceiling is then the lowest of them.
	NodeCeilings map[string]int `json:"nodeCeilings,omitempty"`
	// NodeCeilingBounded records whether each node's ladder reached a rung
	// over the loss threshold. False means the ladder ran out first
	// (BENCHMARK_MAX_RATE), so that node's ceiling is a lower bound.
	NodeCeilingBounded map[string]bool `json:"nodeCeilingBounded,omitempty"`
	// SweepOrderSeed seeds the loader-count order of a horizontal sweep
	// (replay with BENCHMARK_ORDER_SEED); zero for suites without a sweep.
	SweepOrderSeed int64 `json:"sweepOrderSeed,omitempty"`
}

// ComputeLossRatio returns the fraction of sent records that were not received
// as unique records. It returns 0 when nothing was sent.
func ComputeLossRatio(sent, receivedUnique int) float64 {
	if sent == 0 {
		return 0
	}
	return float64(sent-receivedUnique) / float64(sent)
}

// ComputeCeiling returns the highest rate below the first rate (in rate
// order) whose loss ratio exceeds maxLoss, or 0 when there is none. Rungs above
// the first failure are ignored even when lossless: a ladder run in parallel
// waves measures one rung past the stop point, and a chance lossless result
// there must not lift the ceiling over a failed rate.
func ComputeCeiling(rungs []RungResult, maxLoss float64) int {
	sorted := slices.Clone(rungs)
	slices.SortStableFunc(sorted, func(a, b RungResult) int { return a.Rate - b.Rate })
	ceiling := 0
	for _, r := range sorted {
		if r.LossRatio > maxLoss {
			break
		}
		ceiling = r.Rate
	}
	return ceiling
}

// ComputeNodeCeilings computes ComputeCeiling separately over each node's
// rungs, keyed by node name.
func ComputeNodeCeilings(rungs []RungResult, maxLoss float64) map[string]int {
	byNode := map[string][]RungResult{}
	for _, r := range rungs {
		byNode[r.Node] = append(byNode[r.Node], r)
	}
	out := make(map[string]int, len(byNode))
	for node, rs := range byNode {
		out[node] = ComputeCeiling(rs, maxLoss)
	}
	return out
}

// LadderRate returns the ladder's i-th rate: rates[i] for the configured
// rates, then the last configured rate plus step for each further rung, as
// long as that does not exceed maxRate. ok is false when the ladder is done.
func LadderRate(i int, rates []int, step, maxRate int) (rate int, ok bool) {
	if i < len(rates) {
		return rates[i], true
	}
	if step <= 0 || len(rates) == 0 {
		return 0, false
	}
	rate = rates[len(rates)-1] + step*(i-len(rates)+1)
	return rate, rate <= maxRate
}

// ComputeNodeCeilingBounded records, per node, whether its ladder observed a
// rung over maxLoss. A node without one stopped at the end of its ladder, so
// its ceiling is only a lower bound.
func ComputeNodeCeilingBounded(rungs []RungResult, maxLoss float64) map[string]bool {
	out := map[string]bool{}
	for _, r := range rungs {
		out[r.Node] = out[r.Node] || r.LossRatio > maxLoss
	}
	return out
}

// SweepRate is the total rate a horizontal sweep runs at: the measured
// ceiling backed off by the safety factor (0.2 runs at 80% of it), rounded
// down to a whole 100 lps and never below 100. The ceiling is the highest
// lossless rate, so sweeping right at it leaves no margin for a slower or
// busier node.
func SweepRate(ceiling int, safety float64) int {
	rate := int(float64(ceiling)*(1-safety)) / 100 * 100
	return max(rate, 100)
}

// BaselineSweepRate is the total rate the baseline's sweep ran at, which gate
// runs reuse. Baselines recorded before the safety factor swept at the
// ceiling itself.
func BaselineSweepRate(b Baseline) int {
	if b.SweepRate > 0 {
		return b.SweepRate
	}
	return b.Ceiling
}

// LowestCeiling is the smallest of the per-node ceilings, or 0 when there are
// none. Using it for the sweep keeps the sweep within every node's ceiling.
func LowestCeiling(ceilings map[string]int) int {
	lowest := 0
	first := true
	for _, c := range ceilings {
		if first || c < lowest {
			lowest, first = c, false
		}
	}
	return lowest
}

// Write stores the result as JSON at <dir>/benchmark/<Suite>-results.json,
// creating directories as needed, and returns the path written.
func (r SuiteResult) Write(dir string) (string, error) {
	if r.Suite == "" {
		return "", errors.New("cannot write benchmark results without a suite name")
	}
	benchDir := filepath.Join(dir, "benchmark")
	if err := os.MkdirAll(benchDir, 0o755); err != nil {
		return "", fmt.Errorf("creating %s: %w", benchDir, err)
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encoding %s results: %w", r.Suite, err)
	}
	path := filepath.Join(benchDir, r.Suite+"-results.json")
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return "", fmt.Errorf("writing %s: %w", path, err)
	}
	return path, nil
}

// LoadSuiteResult reads a SuiteResult previously written by Write.
func LoadSuiteResult(path string) (SuiteResult, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return SuiteResult{}, fmt.Errorf("reading benchmark results: %w", err)
	}
	var r SuiteResult
	if err := json.Unmarshal(data, &r); err != nil {
		return SuiteResult{}, fmt.Errorf("decoding benchmark results %s: %w", path, err)
	}
	return r, nil
}

// ResolveCeiling returns the rate ceiling to use. A positive envCeiling
// (BENCHMARK_CEILING) takes precedence; otherwise the ceiling is read from the
// singlecontainer artifact at artifactPath.
func ResolveCeiling(envCeiling int, artifactPath string) (int, error) {
	if envCeiling > 0 {
		return envCeiling, nil
	}
	r, err := LoadSuiteResult(artifactPath)
	if err != nil {
		return 0, fmt.Errorf("no rate ceiling available: run the singlecontainer suite first or set BENCHMARK_CEILING: %w", err)
	}
	if r.Ceiling <= 0 {
		return 0, fmt.Errorf("no rate ceiling available in %s: no rung met the loss threshold; run the singlecontainer suite with a lower rate ladder or set BENCHMARK_CEILING", artifactPath)
	}
	return r.Ceiling, nil
}

// FormatRung renders one rung as a single log line.
func FormatRung(r RungResult) string {
	est := ""
	if r.SentEstimated {
		est = " (ESTIMATED)"
	}
	return fmt.Sprintf("rung loaders=%d rate=%d sent=%d%s received=%d loss=%.4f cpu(mean/peak)=%.3f/%.3f cpu_s=%s ghz=%s gcycles=%s mem(mean/peak MiB)=%.1f/%.1f samples=%d source=%s consume=%s",
		r.Loaders, r.Rate, r.Sent, est, r.Received, r.LossRatio,
		r.Resources.MeanCores, r.Resources.PeakCores, formatCPUSeconds(r.CPUSeconds), formatGHz(r.CPUMHz), formatCPUSeconds(r.CPUGigacycles),
		r.Resources.MeanBytes/(1<<20), r.Resources.PeakBytes/(1<<20),
		r.Resources.Samples, r.Resources.Source, formatConsume(r.TimeToConsumeMs))
}

// formatCPUSeconds renders a CPUSeconds value, or "n/a" when unavailable.
func formatCPUSeconds(s float64) string {
	if s < 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.1f", s)
}

// formatGHz renders a CPUMHz value in GHz, or "n/a" when unavailable.
func formatGHz(mhz float64) string {
	if mhz <= 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.2f", mhz/1000)
}

// formatConsume renders a TimeToConsumeMs value in seconds, or "unreached".
func formatConsume(ms int64) string {
	if ms < 0 {
		return "unreached"
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}

// Summary renders the rungs as a fixed-width table. The row matching the
// suite's ceiling is marked with "<- ceiling".
func (r SuiteResult) Summary() string {
	var sb strings.Builder
	tw := tabwriter.NewWriter(&sb, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "Loaders\tRate\tSent\tReceived\tThroughput\tLoss%\tCPU mean\tCPU peak\tCPU-s\tGHz\tGcycles\tMem mean (MiB)\tMem peak (MiB)\tConsume")
	for _, rung := range r.Rungs {
		var markers []string
		if rung.Rate == r.Ceiling {
			markers = append(markers, "<- ceiling")
		}
		if rung.SentEstimated {
			markers = append(markers, "(sent estimated)")
		}
		marker := strings.Join(markers, " ")
		fmt.Fprintf(tw, "%d\t%d\t%d\t%d\t%.1f\t%.2f\t%.3f\t%.3f\t%s\t%s\t%s\t%.1f\t%.1f\t%s\t%s\n",
			rung.Loaders, rung.Rate, rung.Sent, rung.Received, rung.Throughput,
			rung.LossRatio*100,
			rung.Resources.MeanCores, rung.Resources.PeakCores, formatCPUSeconds(rung.CPUSeconds), formatGHz(rung.CPUMHz), formatCPUSeconds(rung.CPUGigacycles),
			rung.Resources.MeanBytes/(1<<20), rung.Resources.PeakBytes/(1<<20),
			formatConsume(rung.TimeToConsumeMs), marker)
	}
	// Flush errors cannot occur: the writer targets an in-memory builder.
	_ = tw.Flush()
	return sb.String()
}
