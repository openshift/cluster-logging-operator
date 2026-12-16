package regression

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	obs "github.com/openshift/cluster-logging-operator/api/observability/v1"
	"github.com/openshift/cluster-logging-operator/internal/constants"
	"github.com/openshift/cluster-logging-operator/test/benchmark/support"
)

const (
	suiteName = "regression"

	// metricsWaitTimeout bounds the wait for the first collector metrics
	// sample after deploy; fresh pods typically need 30-60s, but repeated
	// deployments on a loaded cluster (and slow prometheus paths) can need
	// longer — 6m keeps the wait from being the flake point.
	metricsWaitTimeout = 6 * time.Minute

	regenerateHint = "BENCHMARK_REGENERATE_BASELINE=true make test-benchmark-regression"
)

// plan is what one regression run measures: the fixed rung repeated reps
// times, then the horizontal sweep dividing ceiling across each loader count,
// in the order orderSeed shuffles them into.
type plan struct {
	rate      int
	reps      int
	ceiling   int
	sweepRate int
	// messageBytes is the approximate log line size (0: unpadded).
	messageBytes int
	loaders      []int
	seed         int64
	orderSeed    int64
	runDuration  time.Duration
	// nodes run the rungs, one rung per node at a time.
	nodes []support.Node
}

var _ = Describe("[benchmark] viaq v1 regression gate", Label("benchmark"), func() {
	var cfg support.Config

	BeforeEach(func() {
		var err error
		cfg, err = support.LoadConfig()
		if err != nil {
			Fail(fmt.Sprintf("invalid benchmark configuration: %v", err))
		}
		if !cfg.RunBenchmark {
			Skip("set RUN_BENCHMARK_TESTS=true")
		}
		if cfg.EnvFile != "" {
			fmt.Fprintf(GinkgoWriter, "settings file %s: %v\n", cfg.EnvFile, cfg.EnvFileSettings)
		}
	})

	It("regenerates the baseline artifact", func() {
		if !cfg.RegenerateBaseline {
			Skip("set BENCHMARK_REGENERATE_BASELINE=true to regenerate the baseline")
		}
		// Ceiling precedence: BENCHMARK_CEILING, then the singlecontainer
		// artifact (same resolution as the horizontal suite).
		ceiling, err := support.ResolveCeiling(cfg.Ceiling,
			filepath.Join(cfg.ArtifactDir, "benchmark", "singlecontainer-results.json"))
		if err != nil {
			Fail(fmt.Sprintf("cannot resolve the sweep ceiling (run the singlecontainer suite or set BENCHMARK_CEILING): %v", err))
		}
		if _, set := os.LookupEnv("BENCHMARK_LOADERS"); set && !slices.Equal(cfg.Loaders, support.DefaultLoaders) {
			fmt.Fprintf(GinkgoWriter, "WARNING: BENCHMARK_LOADERS=%v ignored: the baseline is always generated at %v\n",
				cfg.Loaders, support.DefaultLoaders)
		}

		got, failures := measure(cfg, plan{
			rate:         cfg.RegressionRate,
			reps:         cfg.RegressionReps,
			ceiling:      ceiling,
			sweepRate:    support.SweepRate(ceiling, cfg.SweepSafety),
			messageBytes: cfg.MessageBytes,
			loaders:      support.DefaultLoaders,
			seed:         cfg.Seed,
			orderSeed:    cfg.OrderSeed,
			runDuration:  cfg.RunDuration,
			nodes:        resolveNodes(cfg),
		})
		plotCurves(cfg.ArtifactDir, got, nil)
		writeCandidate(cfg.ArtifactDir, got)

		// A baseline that encodes loss or an unfittable curve would make every
		// later gate meaningless, so it is never written.
		if got.FixedRung.LossRatio > 0 {
			failures = append(failures, fmt.Sprintf("fixed rung at %d lps lost %.4f%% (worst repetition); zero loss is required",
				got.FixedRung.Rate, got.FixedRung.LossRatio*100))
		}
		failures = append(failures, support.HorizontalLossFailures(got.Horizontal)...)
		Expect(failures).To(BeEmpty(), "baseline NOT written to %s:\n%s", support.BaselinePath(), strings.Join(failures, "\n"))

		Expect(got.Write(support.BaselinePath())).To(Succeed())
		fmt.Fprintf(GinkgoWriter, "baseline written: %s (review and commit the diff)\n", support.BaselinePath())
	})

	It("gates against the committed baseline", func() {
		if cfg.RegenerateBaseline {
			Skip("BENCHMARK_REGENERATE_BASELINE=true: regenerating, not gating")
		}
		path := support.BaselinePath()
		base, err := support.LoadBaseline(path)
		if err != nil {
			Fail(fmt.Sprintf("no usable regression baseline at %s; generate one with `%s` and commit it: %v", path, regenerateHint, err))
		}
		if base.Ceiling <= 0 || len(base.LoaderCounts) == 0 || base.FixedRung.Rate <= 0 {
			Fail(fmt.Sprintf("baseline %s is incomplete (ceiling=%d loaderCounts=%v fixedRung.rate=%d); regenerate it with `%s`",
				path, base.Ceiling, base.LoaderCounts, base.FixedRung.Rate, regenerateHint))
		}

		p := gatePlan(cfg, base)
		p.nodes = resolveNodes(cfg)
		got, failures := measure(cfg, p)
		plotCurves(cfg.ArtifactDir, got, base.Curves)
		writeCandidate(cfg.ArtifactDir, got)

		cmpFailures, warnings := support.CompareBaselines(base, got,
			cfg.RegressionTolerance, cfg.RegressionSlopeTolerance, cfg.RegressionVarTolerance)
		failures = append(failures, cmpFailures...)

		report := support.ComparisonReport(base, got)
		fmt.Fprintf(GinkgoWriter, "%s\n", report)
		for _, w := range warnings {
			fmt.Fprintf(GinkgoWriter, "WARNING: %s\n", w)
		}
		Expect(failures).To(BeEmpty(),
			"regression gate failed against baseline %s (commit %s, node %s):\n%s\n\n%s",
			path, base.ProducedByCommit, base.Node, strings.Join(failures, "\n"), report)
	})
})

// gatePlan measures exactly what the baseline measured: its fixed rate,
// ceiling, loader counts, seed and run duration. Env settings that disagree
// are ignored with a warning. Repetitions come from BENCHMARK_REGRESSION_REPS.
func gatePlan(cfg support.Config, base support.Baseline) plan {
	warn := func(format string, args ...any) {
		fmt.Fprintf(GinkgoWriter, "WARNING: "+format+"\n", args...)
	}
	if cfg.RegressionRate != base.FixedRung.Rate {
		warn("BENCHMARK_REGRESSION_RATE=%d ignored: gating at the baseline's fixed rate %d", cfg.RegressionRate, base.FixedRung.Rate)
	}
	if cfg.Ceiling > 0 && cfg.Ceiling != base.Ceiling {
		warn("BENCHMARK_CEILING=%d ignored: gating at the baseline's ceiling %d", cfg.Ceiling, base.Ceiling)
	}
	if !slices.Equal(cfg.Loaders, base.LoaderCounts) {
		warn("BENCHMARK_LOADERS=%v ignored: gating at the baseline's loader counts %v", cfg.Loaders, base.LoaderCounts)
	}
	if cfg.MessageBytes != base.MessageBytes {
		warn("BENCHMARK_MESSAGE_BYTES=%d ignored: gating with the baseline's line size %d (0: unpadded)", cfg.MessageBytes, base.MessageBytes)
	}
	if cfg.Seed != base.Seed {
		warn("BENCHMARK_SEED=%d ignored: gating with the baseline's seed %d", cfg.Seed, base.Seed)
	}
	runDuration := cfg.RunDuration
	if d, err := time.ParseDuration(base.RunDuration); err != nil || d <= 0 {
		warn("baseline runDuration %q unusable; using BENCHMARK_RUN_DURATION=%s", base.RunDuration, cfg.RunDuration)
	} else {
		if d != cfg.RunDuration {
			warn("BENCHMARK_RUN_DURATION=%s ignored: gating with the baseline's run duration %s", cfg.RunDuration, d)
		}
		runDuration = d
	}
	return plan{
		rate:    base.FixedRung.Rate,
		reps:    cfg.RegressionReps,
		ceiling: base.Ceiling,
		// The same total rate the baseline swept at, so the curves compare.
		sweepRate: support.BaselineSweepRate(base),
		// The baseline's line size: the same bytes per record as measured.
		messageBytes: base.MessageBytes,
		loaders:      base.LoaderCounts,
		seed:         base.Seed,
		// A fresh order per run (unless BENCHMARK_ORDER_SEED replays one):
		// the order is not part of what is compared.
		orderSeed:   cfg.OrderSeed,
		runDuration: runDuration,
	}
}

// measure runs the plan and reduces it to a Baseline-shaped result. Every rung
// is persisted to <artifact dir>/benchmark/regression-results.json as it
// completes. Measurement problems that do not abort the run (no resource
// samples, unfittable curves) are returned as failures.
func measure(cfg support.Config, p plan) (support.Baseline, []string) {
	doc := support.NewPayloadConfigDoc(p.seed).PaddedTo(p.messageBytes)
	clusterVersion := support.ClusterVersion()
	result := support.SuiteResult{
		Suite:          suiteName,
		Timestamp:      time.Now(),
		Seed:           p.seed,
		ClusterVersion: clusterVersion,
		Ceiling:        p.ceiling,
		SweepRate:      p.sweepRate,
		MessageBytes:   p.messageBytes,
		SweepOrderSeed: p.orderSeed,
	}
	var (
		mu        sync.Mutex
		failures  []string
		seenNodes = map[string]bool{}
	)
	// record runs with mu held.
	record := func(r support.RungResult) {
		fmt.Fprintln(GinkgoWriter, support.FormatRung(r))
		result.Rungs = append(result.Rungs, r)
		path, err := result.Write(cfg.ArtifactDir)
		Expect(err).ToNot(HaveOccurred())
		fmt.Fprintf(GinkgoWriter, "artifact: %s\n", path)
		if r.Node != "" {
			seenNodes[r.Node] = true
		}
		if r.Resources.Samples == 0 {
			failures = append(failures, fmt.Sprintf("no resource samples collected with %d loaders at %d lps (source=%s); check metrics access",
				r.Loaders, r.Rate, r.Resources.Source))
		}
	}

	// One queue: the fixed-rung repetitions, then the sweep in shuffled order.
	// Each node runs one rung at a time, so rungs never share a node.
	fmt.Fprintf(GinkgoWriter, "ceiling %d lps; sweeping at %d lps\n", p.ceiling, p.sweepRate)
	order := support.SweepOrder(p.loaders, p.orderSeed)
	fmt.Fprintf(GinkgoWriter, "sweep order %v (replay with BENCHMARK_ORDER_SEED=%d) on %d node(s): %v\n",
		order, p.orderSeed, len(p.nodes), support.NodeNames(p.nodes))
	type job struct {
		fixed    bool
		loaders  int
		total    int
		describe string
	}
	jobs := make([]job, 0, p.reps+len(order))
	for i := 0; i < p.reps; i++ {
		jobs = append(jobs, job{fixed: true, loaders: 1, total: p.rate,
			describe: fmt.Sprintf("fixed rung %d/%d at %d lps", i+1, p.reps, p.rate)})
	}
	for _, n := range order {
		jobs = append(jobs, job{loaders: n, total: p.sweepRate,
			describe: fmt.Sprintf("horizontal sweep: %d loaders sharing %d lps", n, p.sweepRate)})
	}
	measured := make([]*support.RungResult, len(jobs))
	errs := support.RunOnNodes(p.nodes, len(jobs), func(i int, node support.Node) {
		j := jobs[i]
		fmt.Fprintf(GinkgoWriter, "%s on %s\n", j.describe, node.Name)
		r := runRung(j.loaders, j.total, p.runDuration, cfg, doc, node)
		mu.Lock()
		defer mu.Unlock()
		measured[i] = &r
		record(r)
	})
	for _, err := range errs {
		failures = append(failures, err.Error())
	}
	reps := make([]support.RungResult, 0, p.reps)
	horizontal := make([]support.RungResult, 0, len(order))
	for i, r := range measured {
		switch {
		case r == nil:
			// failed; already reported through errs
		case jobs[i].fixed:
			reps = append(reps, *r)
		default:
			horizontal = append(horizontal, *r)
		}
	}

	// Retry CPU reads that failed during the run (thanos timeouts from the
	// test host); the data is history, so it is usually there by now.
	for _, err := range append(support.ResolveMissingCPU(reps, support.CPUResolveTimeout, collectorCPUHistory),
		support.ResolveMissingCPU(horizontal, support.CPUResolveTimeout, collectorCPUHistory)...) {
		fmt.Fprintf(GinkgoWriter, "WARNING: %v; that rung is left out of the cpu curve\n", err)
	}
	result.Rungs = append(append([]support.RungResult(nil), reps...), horizontal...)
	if path, err := result.Write(cfg.ArtifactDir); err != nil {
		fmt.Fprintf(GinkgoWriter, "WARNING: rewriting %s: %v\n", path, err)
	}
	fmt.Fprintf(GinkgoWriter, "%s\n", result.Summary())

	// Stored by loader count so baseline diffs line up; SweepOrder keeps the
	// run order.
	slices.SortFunc(horizontal, func(a, b support.RungResult) int { return a.Loaders - b.Loaders })

	fits, fitErrs := support.FitCurves(horizontal)
	for _, m := range support.CurveMetrics {
		if err, ok := fitErrs[m]; ok {
			failures = append(failures, fmt.Sprintf("cannot fit %s vs loaders: %v", m, err))
		}
	}

	nodeList := make([]string, 0, len(seenNodes))
	for n := range seenNodes {
		nodeList = append(nodeList, n)
	}
	sort.Strings(nodeList)

	return support.Baseline{
		GeneratedAt:      time.Now().UTC(),
		Node:             strings.Join(nodeList, ","),
		ClusterVersion:   clusterVersion,
		ProducedByCommit: support.CurrentCommit(),
		Seed:             p.seed,
		RunDuration:      p.runDuration.String(),
		Ceiling:          p.ceiling,
		SweepRate:        p.sweepRate,
		MessageBytes:     p.messageBytes,
		LoaderCounts:     append([]int(nil), p.loaders...),
		SweepOrderSeed:   p.orderSeed,
		SweepOrder:       order,
		FixedRung:        support.MedianFixedRung(p.rate, reps),
		Curves:           fits,
		Horizontal:       horizontal,
	}, failures
}

// collectorCPUHistory reads a rung collector's CPU counter from Prometheus
// history.
func collectorCPUHistory(namespace, pod string) support.CPUHistory {
	return support.PrometheusCPUHistory(namespace, pod, constants.CollectorName)
}

// resolveNodes picks the nodes rungs run on (BENCHMARK_NODES, or every
// ready worker), failing the spec when none are usable.
func resolveNodes(cfg support.Config) []support.Node {
	nodes, err := support.ResolveNodes(cfg.Nodes)
	if err != nil {
		Fail(fmt.Sprintf("cannot choose nodes for the rungs: %v", err))
	}
	return nodes
}

// writeCandidate stores this run's baseline-shaped result in the artifact dir
// so a reviewer can inspect it, or promote it after an intended change.
func writeCandidate(artifactDir string, b support.Baseline) {
	path := filepath.Join(artifactDir, "benchmark", suiteName+"-candidate-baseline.json")
	if err := b.Write(path); err != nil {
		fmt.Fprintf(GinkgoWriter, "WARNING: writing candidate baseline: %v\n", err)
		return
	}
	fmt.Fprintf(GinkgoWriter, "candidate baseline: %s\n", path)
}

// plotCurves writes one PNG per fitted metric, overlaying the baseline's line
// when base is non-nil. Plotting never fails the run.
func plotCurves(artifactDir string, got support.Baseline, base map[string]support.Fit) {
	runDuration, err := time.ParseDuration(got.RunDuration)
	if err != nil {
		fmt.Fprintf(GinkgoWriter, "WARNING: run duration %q unusable for plot units: %v\n", got.RunDuration, err)
		return
	}
	paths, errs := support.PlotCurves(artifactDir, suiteName, got.Horizontal, got.Curves, base, runDuration)
	for _, err := range errs {
		fmt.Fprintf(GinkgoWriter, "WARNING: %v\n", err)
	}
	for _, p := range paths {
		fmt.Fprintf(GinkgoWriter, "plot: %s\n", p)
	}
}

// runRung deploys a fresh framework with n loaders that together emit total
// records per second, waits until collector metrics are available, releases
// the loaders (sampling resources over exactly the emission window), measures
// the time until the receiver has consumed every sent record, waits for the
// receiver count to settle and tears down.
func runRung(n, total int, runDuration time.Duration, cfg support.Config, doc support.PayloadConfigDoc, node support.Node) support.RungResult {
	rates := support.DivideRate(total, n)
	specs := make([]support.LoaderSpec, n)
	for i := range specs {
		specs[i] = support.LoaderSpec{Name: fmt.Sprintf("loader-%d", i), RatePerSecond: rates[i], Duration: runDuration}
	}
	fw, err := support.DeployBenchmarkFramework(cfg.LoadClientImage, doc, node, specs...)
	Expect(err).ToNot(HaveOccurred())
	defer fw.Cleanup()

	af := support.NewAutoFetcher(fw.Namespace, fw.Pod.Name, constants.CollectorName)
	Expect(support.WaitForMetrics(af.Fetch, metricsWaitTimeout)).To(Succeed(),
		"collector metrics never became available; loaders were not started")

	Expect(support.ReleaseLoaders(fw, specs...)).To(Succeed())
	released := time.Now()
	sampler := support.NewSampler(cfg.SampleInterval, af.Fetch).WithSource(af.Source)
	sampler.Start()

	// Emission window. The node's clock speed is sampled throughout, so CPU
	// can be compared across nodes running at different turbo frequencies.
	cpuMHz := support.SampleCPUMHz(support.CPUMHzReader(fw), runDuration, support.CPUMHzSampleInterval)

	sent, anyEstimated := 0, false
	for _, spec := range specs {
		c, estimated, sentErr := support.SentCount(fw, spec)
		if sentErr != nil {
			fmt.Fprintf(GinkgoWriter, "WARNING: %s sent count unreadable (%v); using rate x duration = %d, which overstates sent: loss for this rung is likely overstated\n",
				spec.Name, sentErr, c)
		}
		sent += c
		anyEstimated = anyEstimated || estimated
	}
	stats := sampler.Stop() // end of emission: sampling window == load window

	countFn := func() (int, error) {
		out, err := fw.RunCommand(string(obs.OutputTypeHTTP), "bash", "-c", support.CountCommand("/tmp/app-logs"))
		if err != nil {
			return 0, err
		}
		return support.ParseCount(out)
	}
	timeToConsume, consumeErr := support.WaitForConsumed(countFn, sent, released, fw.GetMaxReadDuration())
	if consumeErr != nil {
		fmt.Fprintf(GinkgoWriter, "WARNING: receiver never reached the sent count (%v); timeToConsumeMs recorded as unreached\n", consumeErr)
	}
	received, err := support.WaitForDrain(countFn, cfg.SettleDuration, fw.GetMaxReadDuration())
	Expect(err).ToNot(HaveOccurred())
	// Total collector CPU from loader release until the receiver had every
	// record (or, after loss, until it settled), read from Prometheus
	// history. A read that fails here is retried at the end of the suite.
	drained := time.Now()
	if timeToConsume >= 0 {
		drained = released.Add(time.Duration(timeToConsume) * time.Millisecond)
	}
	cpuSeconds, cpuErr := support.MeasureCPUSeconds(
		support.PrometheusCPUHistory(fw.Namespace, fw.Pod.Name, constants.CollectorName),
		released, drained, support.CPUResolveTimeout)
	if cpuErr != nil {
		fmt.Fprintf(GinkgoWriter, "WARNING: total collector cpu not resolved yet (%v); will retry at the end of the suite\n", cpuErr)
	}
	if cpuMHz < 0 {
		fmt.Fprintf(GinkgoWriter, "WARNING: node clock speed unreadable; cpuGigacycles recorded as n/a\n")
	}

	return support.RungResult{
		Loaders:         n,
		Rate:            total,
		Sent:            sent,
		SentEstimated:   anyEstimated,
		Received:        received,
		Throughput:      float64(received) / runDuration.Seconds(),
		LossRatio:       support.ComputeLossRatio(sent, received),
		Resources:       stats,
		TimeToConsumeMs: timeToConsume,
		CPUSeconds:      cpuSeconds,
		CPUMHz:          cpuMHz,
		CPUGigacycles:   support.Gigacycles(cpuSeconds, cpuMHz),
		Namespace:       fw.Namespace,
		Pod:             fw.Pod.Name,
		ReleasedAt:      released,
		DrainedAt:       drained,
		Node:            fw.Pod.Spec.NodeName,
	}
}
